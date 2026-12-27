package hub

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// SessionTTL is how long a dashboard sign-in lasts. Thirty days is long
// enough that an operator is not signing in every morning and short enough
// that a laptop left behind stops working eventually. It is fixed rather than
// configured: nothing in a deployment has yet had a reason to disagree.
const SessionTTL = 30 * 24 * time.Hour

// Viewer is who is looking at the dashboard: the user who signed in, the
// organizations they belong to, and the one they are currently looking at.
//
// It is the dashboard's half of what a token is to the API. Every page turns
// it into a [model.Principal] and reads through that, so a page cannot read
// an organization the viewer is not a member of even if a URL asks it to.
type Viewer struct {
	User          model.User
	Organizations []model.Organization // sorted by name; empty for an admin who is a member of none
	Current       model.Organization   // the zero value when Organizations is empty
	Role          model.Role
	// Reach is which projects of Current the viewer reaches, read once when the session is resolved.
	Reach model.Reach
}

// Principal is the viewer as the rest of the service takes it. A viewer with
// no organization yields one with no organization, which reads as empty
// everywhere rather than as an error: an admin who is a member of nothing
// sees an empty fleet and their own page.
func (v Viewer) Principal() model.Principal {
	user := v.User
	return model.Principal{OrgID: v.Current.ID, User: &user, Role: v.Role, Reach: v.Reach}
}

// SignInResult is how a correct password ended. Exactly one of Session and
// Pending is set: a session when nothing more is asked, and otherwise a
// pending sign-in, which is no session and reaches no page but the second
// step and the enrolment.
type SignInResult struct {
	// Session is the session cookie's value, once.
	Session string
	// Pending is the pending sign-in cookie's value, once.
	Pending string
	// Enrol is true for a pending sign-in whose user must enrol a second
	// factor first, and false for one that is asked for a code.
	Enrol bool
}

// SignIn checks an email and a password and opens a session, returning the
// cookie value once -- unless a second factor stands in the way, when it opens
// a pending sign-in instead and no session at all. Every way of getting the
// password wrong -- an unknown email, a wrong password, a deactivated user --
// comes back as ErrUnauthorized, so the page that reports it cannot say which.
// ip and userAgent are recorded on the session for the user's own "sign out
// everywhere" page; neither gates sign-in, since the login rate limit that
// does is the web package's own, ahead of this call.
func (s *Service) SignIn(ctx context.Context, email, password, ip, userAgent string) (SignInResult, error) {
	user, err := s.st.AuthenticateUser(ctx, email, password)
	if err != nil {
		s.log.Info("hub: sign-in refused", "email", email, "reason", err)
		return SignInResult{}, ErrUnauthorized
	}
	return s.afterPassword(ctx, user, ip, userAgent)
}

// afterPassword is the decision every way of proving a password ends in: a
// user with a second factor, or on a hub that requires one, is held at a
// pending sign-in, and anybody else gets a session.
func (s *Service) afterPassword(ctx context.Context, user model.User, ip, userAgent string) (SignInResult, error) {
	if user.TwoFactor || s.requireTwoFactor {
		return SignInResult{Pending: s.openPending(user.ID), Enrol: !user.TwoFactor}, nil
	}
	secret, err := s.st.CreateSessionWithoutSecondFactor(ctx, user.ID, SessionTTL, ip, userAgent)
	if errors.Is(err, store.ErrTwoFactorEnabled) {
		// The person enrolled while the password was being checked.
		return SignInResult{Pending: s.openPending(user.ID)}, nil
	}
	if err != nil {
		return SignInResult{}, err
	}
	return SignInResult{Session: secret}, nil
}

// SignOut ends the session a cookie names. A cookie that resolves to nothing
// is already signed out, which is not an error.
func (s *Service) SignOut(ctx context.Context, secret string) error {
	return s.st.DeleteSession(ctx, secret)
}

// Sessions returns everywhere v's user currently holds a session: where it
// was opened from and when. It takes the viewer rather than a bare user id so
// the organization-scoped call convention holds here too -- there is no path
// by which a visitor asks about anyone's sessions but their own.
func (s *Service) Sessions(ctx context.Context, v Viewer) ([]store.Session, error) {
	return s.st.SessionsForUser(ctx, v.User.ID)
}

// SignOutEverywhere ends every session v's user holds, the one the request
// making this call is using included. The dashboard is otherwise read-only;
// this is the one write it gets, and only on the signed-in visitor's own data.
func (s *Service) SignOutEverywhere(ctx context.Context, v Viewer) error {
	return s.st.DeleteSessionsForUser(ctx, v.User.ID)
}

// Viewer resolves a session cookie to who is looking at the dashboard.
// wantOrgID is the organization the visitor last chose; it is honoured only
// when they are a member of it, and otherwise the first organization they
// belong to answers.
func (s *Service) Viewer(ctx context.Context, secret, wantOrgID string) (Viewer, error) {
	user, err := s.st.SessionUser(ctx, secret)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return Viewer{}, ErrUnauthorized
		}
		return Viewer{}, err
	}
	// A single sign-on session lasts only while the pin it was opened under does. A session whose user has no
	// second factor is no session on a hub that requires one, unless the issuer's sign-in stood in for it.
	sso := strings.HasPrefix(secret, store.SingleSignOnPrefix)
	if (sso && !s.sso.stands(secret, user.Email)) || (!sso && s.requireTwoFactor && !user.TwoFactor) {
		if err := s.st.DeleteSession(ctx, secret); err != nil {
			return Viewer{}, err
		}
		return Viewer{}, ErrUnauthorized
	}
	memberships, err := s.st.MembershipsForUser(ctx, user.ID)
	if err != nil {
		return Viewer{}, err
	}
	v := Viewer{User: user, Organizations: make([]model.Organization, 0, len(memberships))}
	for _, m := range memberships {
		v.Organizations = append(v.Organizations, m.Organization)
	}
	// The membership is the check: an organization id from a cookie that the
	// viewer is not a member of never becomes the one they read through.
	for _, m := range memberships {
		if m.Organization.ID == wantOrgID {
			return s.withReach(ctx, v, m)
		}
	}
	if len(memberships) > 0 {
		return s.withReach(ctx, v, memberships[0])
	}
	return v, nil
}

// withReach makes m's organization the viewer's current one and fills its reach: everything for an owner or an
// admin, otherwise the projects of one read of the member's grants.
func (s *Service) withReach(ctx context.Context, v Viewer, m store.OrganizationMembership) (Viewer, error) {
	v.Current, v.Role = m.Organization, m.Role
	if m.Role == model.RoleOwner || m.Role == model.RoleAdmin {
		v.Reach = model.ReachAll()
		return v, nil
	}
	reach, err := s.memberReach(ctx, m.Organization.ID, v.User.ID, m.Role)
	if err != nil {
		return Viewer{}, err
	}
	v.Reach = reach
	return v, nil
}

// memberReach is what a member holding role reaches in the organization: everything for an owner or an admin,
// otherwise the projects of one read of their grants.
func (s *Service) memberReach(ctx context.Context, orgID, userID string, role model.Role) (model.Reach, error) {
	if role == model.RoleOwner || role == model.RoleAdmin {
		return model.ReachAll(), nil
	}
	grants, err := s.st.Org(orgID).GrantsForMember(ctx, userID)
	if err != nil {
		return model.Reach{}, err
	}
	roles := make(map[string]model.Role, len(grants))
	for _, g := range grants {
		roles[g.ProjectID] = g.Role
	}
	return model.CombineGrants(role, roles), nil
}

// OrganizationHosts is one organization and the number of hosts in it: what
// the platform operator's page lists, and all it lists.
type OrganizationHosts struct {
	model.Organization
	Hosts int
}

// AdminOrganizations returns every organization on the hub with its host
// count. It is the one read in the service that crosses organizations on
// behalf of a person, so it is gated here rather than by the page that shows
// it: a viewer who is not the platform operator gets ErrForbidden.
func (s *Service) AdminOrganizations(ctx context.Context, v Viewer) ([]OrganizationHosts, error) {
	if !v.User.IsAdmin {
		return nil, fmt.Errorf("%w: not a platform admin", ErrForbidden)
	}
	orgs, err := s.st.ListOrganizations(ctx)
	if err != nil {
		return nil, err
	}
	counts, err := s.st.Across().HostCountsAcrossOrganizations(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]OrganizationHosts, 0, len(orgs))
	for _, org := range orgs {
		out = append(out, OrganizationHosts{Organization: org, Hosts: counts[org.ID]})
	}
	return out, nil
}

// CanOperateIn reports whether the viewer may write inside a project: it reaches it and its role there is operator
// or above. The dashboard draws a project's buttons from it.
func (v Viewer) CanOperateIn(projectID string) bool { return CanOperate(v.Principal(), projectID) }

// CanConfigurePreviews reports whether the viewer may change an application's preview settings: an owner or an admin
// that reaches every project, the same rule Service.SetPreviewSettings holds.
func (v Viewer) CanConfigurePreviews() bool { return requireOwnerOrAdmin(v.Principal()) == nil }
