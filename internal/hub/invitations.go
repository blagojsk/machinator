package hub

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// InvitationPath is where an invitation's link is mounted; the link is this and the secret.
const InvitationPath = "/invite/"

// InvitationTTL is how long an invitation stays acceptable.
const InvitationTTL = 7 * 24 * time.Hour

// MinPasswordLength is the shortest password a person may choose when accepting an invitation.
const MinPasswordLength = 12

// ErrPasswordTooShort is returned for a password shorter than MinPasswordLength; nothing is written.
var ErrPasswordTooShort = fmt.Errorf("the password needs at least %d characters", MinPasswordLength)

// ErrInvalidInvitation is returned for an address or role that cannot be invited.
var ErrInvalidInvitation = errors.New("invalid invitation")

// InvitationLink is the link an invitation's secret opens, built on the hub's public URL with or without a
// trailing slash.
func InvitationLink(publicURL, secret string) string {
	return strings.TrimRight(publicURL, "/") + InvitationPath + secret
}

const (
	// ReasonNoSMTP is why an invitation's email was not sent when no SMTP server is configured.
	ReasonNoSMTP = "no SMTP server configured"
	// ReasonNoPublic is why it was not sent when the hub has no public URL to build the link on.
	ReasonNoPublic = "no public URL configured"
	// ReasonDailyLimit is why it was not sent when the organization has reached its daily cap.
	ReasonDailyLimit = "daily limit reached"
	// ReasonFailed is why it was not sent when the delivery failed or timed out.
	ReasonFailed = "delivery failed"
)

const (
	invitationMailTimeout = 10 * time.Second
	invitationMailWindow  = 24 * time.Hour
)

// InvitationDelivery says whether an invitation's email was sent and, when it was not, why (one of the Reason
// constants). The invitation and its link stand either way.
type InvitationDelivery struct {
	Sent   bool
	Reason string
}

// CreateInvitation offers a membership to an address and returns the secret once, with whether its email was sent.
// Only a person who is owner or admin may; an admin may not offer owner. A token is refused whatever its scopes.
func (s *Service) CreateInvitation(ctx context.Context, p model.Principal, email string,
	role model.Role) (model.Invitation, string, InvitationDelivery, error) {
	if p.Token != nil || p.User == nil {
		return model.Invitation{}, "", InvitationDelivery{}, fmt.Errorf("%w: a token cannot invite", ErrForbidden)
	}
	if err := requireOwnerOrAdmin(p); err != nil {
		return model.Invitation{}, "", InvitationDelivery{}, err
	}
	return s.invite(ctx, p.OrgID, p.Actor(), p.Role, email, role)
}

// CreateInvitationAs is the command line's door: the operator who runs it owns the hub, so any role may be offered,
// and actor names them in the event.
func (s *Service) CreateInvitationAs(ctx context.Context, orgID, actor, email string,
	role model.Role) (model.Invitation, string, InvitationDelivery, error) {
	return s.invite(ctx, orgID, actor, model.RoleOwner, email, role)
}

func (s *Service) invite(ctx context.Context, orgID, actor string, by model.Role, email string,
	role model.Role) (model.Invitation, string, InvitationDelivery, error) {
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Name != "" || strings.ContainsAny(email, "\r\n") {
		return model.Invitation{}, "", InvitationDelivery{}, fmt.Errorf("%w: %q is not a plain email address", ErrInvalidInvitation, email)
	}
	if !role.Valid() {
		return model.Invitation{}, "", InvitationDelivery{}, fmt.Errorf("%w: %q is not a role", ErrInvalidInvitation, role)
	}
	if role == model.RoleOwner && by != model.RoleOwner {
		return model.Invitation{}, "", InvitationDelivery{}, fmt.Errorf("%w: only an owner may invite an owner", ErrForbidden)
	}
	if _, err := s.st.MemberByEmailOrID(ctx, orgID, addr.Address); err == nil {
		return model.Invitation{}, "", InvitationDelivery{}, fmt.Errorf("%w: %s is already a member", ErrInvalidInvitation, addr.Address)
	} else if !errors.Is(err, store.ErrNotFound) {
		return model.Invitation{}, "", InvitationDelivery{}, err
	}
	inv, secret, err := s.st.CreateInvitation(ctx, orgID, addr.Address, role, InvitationTTL)
	if err != nil {
		return model.Invitation{}, "", InvitationDelivery{}, err
	}
	delivery := s.sendInvitation(ctx, orgID, inv, secret)
	suffix := "; email sent"
	if !delivery.Sent {
		suffix = "; email not sent: " + delivery.Reason
	}
	s.emit(ctx, orgID, model.Event{Kind: model.EventAction, Subject: inv.Email, Severity: model.Info, Actor: actor,
		Message: fmt.Sprintf("invited %s as %s%s", inv.Email, inv.Role, suffix)})
	return inv, secret, delivery, nil
}

// sendInvitation emails the link once, within ten seconds. Nothing but the address and the error is logged.
func (s *Service) sendInvitation(ctx context.Context, orgID string, inv model.Invitation,
	secret string) InvitationDelivery {
	switch {
	case s.mailer == nil:
		return InvitationDelivery{Reason: ReasonNoSMTP}
	case s.publicURL == "":
		return InvitationDelivery{Reason: ReasonNoPublic}
	}
	if s.invitationEmailsPerDay > 0 {
		sent, err := s.st.Org(orgID).CountInvitationEmailsSince(ctx, s.now().Add(-invitationMailWindow))
		if err != nil {
			s.log.Warn("hub: count invitation emails", "error", err)
			return InvitationDelivery{Reason: ReasonFailed}
		}
		if sent >= s.invitationEmailsPerDay {
			return InvitationDelivery{Reason: ReasonDailyLimit}
		}
	}
	org, err := s.st.OrganizationByID(ctx, orgID)
	if err != nil {
		s.log.Warn("hub: invitation email", "to", inv.Email, "error", err)
		return InvitationDelivery{Reason: ReasonFailed}
	}
	subject, body := invitationEmail(org.Name, string(inv.Role), InvitationLink(s.publicURL, secret), inv.ExpiresAt)
	mctx, cancel := context.WithTimeout(ctx, s.mailTimeout)
	defer cancel()
	if err := s.mailer.Send(mctx, inv.Email, subject, body); err != nil {
		s.log.Warn("hub: invitation email not delivered", "to", inv.Email, "error", err)
		return InvitationDelivery{Reason: ReasonFailed}
	}
	return InvitationDelivery{Sent: true}
}

// Invitations lists the organization's outstanding invitations.
func (s *Service) Invitations(ctx context.Context, p model.Principal) ([]model.Invitation, error) {
	if err := requireOwnerOrAdmin(p); err != nil {
		return nil, err
	}
	return s.st.Invitations(ctx, p.OrgID)
}

// RevokeInvitation deletes an outstanding invitation, which kills its link.
func (s *Service) RevokeInvitation(ctx context.Context, p model.Principal, id string) error {
	if p.Token != nil || p.User == nil {
		return fmt.Errorf("%w: a token cannot revoke an invitation", ErrForbidden)
	}
	if err := requireOwnerOrAdmin(p); err != nil {
		return err
	}
	invitations, err := s.st.Invitations(ctx, p.OrgID)
	if err != nil {
		return err
	}
	for _, inv := range invitations {
		if inv.ID == id {
			if err := s.st.DeleteInvitation(ctx, p.OrgID, id); err != nil {
				return err
			}
			s.action(ctx, p, inv.Email, "revoked the invitation of "+inv.Email)
			return nil
		}
	}
	return fmt.Errorf("invitation %q: %w", id, store.ErrNotFound)
}

// InvitationOffer is what a live link shows before anything is accepted.
type InvitationOffer struct {
	OrgID        string
	Organization string
	Email        string
	Role         model.Role
	// HasAccount is true when the address already has a user, who must sign in to accept.
	HasAccount bool
}

// Invitation resolves a link's secret. An unknown, expired, used or revoked secret, and an address whose user is
// deactivated, are one [store.ErrNotFound].
func (s *Service) Invitation(ctx context.Context, secret string) (InvitationOffer, error) {
	inv, err := s.st.InvitationBySecret(ctx, secret)
	if err != nil {
		return InvitationOffer{}, err
	}
	org, err := s.st.OrganizationByID(ctx, inv.OrgID)
	if err != nil {
		return InvitationOffer{}, err
	}
	offer := InvitationOffer{OrgID: org.ID, Organization: org.Name, Email: inv.Email, Role: inv.Role}
	user, err := s.st.UserByEmail(ctx, inv.Email)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return InvitationOffer{}, err
	case !user.Active:
		return InvitationOffer{}, fmt.Errorf("invitation: %w", store.ErrNotFound)
	default:
		offer.HasAccount = true
	}
	return offer, nil
}

// AcceptInvitation accepts a link. With no signed-in person it creates the user, who is then signed in as /login
// would sign them in; with one, it gives that person the membership, and only when their email is the invitation's.
func (s *Service) AcceptInvitation(ctx context.Context, secret, name, password string, signedIn *model.User,
	ip, userAgent string) (SignInResult, error) {
	offer, err := s.Invitation(ctx, secret)
	if err != nil {
		return SignInResult{}, err
	}
	if signedIn != nil {
		m, err := s.st.AcceptInvitationAsUser(ctx, secret, signedIn.ID)
		if errors.Is(err, store.ErrWrongInvitee) {
			return SignInResult{}, fmt.Errorf("%w: this invitation is for another address", ErrForbidden)
		}
		if err != nil {
			return SignInResult{}, err
		}
		s.emit(ctx, m.OrgID, model.Event{Kind: model.EventAction, Subject: signedIn.Email, Severity: model.Info,
			Actor: signedIn.Email, Message: fmt.Sprintf("%s accepted the invitation as %s", signedIn.Email, offer.Role)})
		return SignInResult{}, nil
	}
	if offer.HasAccount {
		return SignInResult{}, fmt.Errorf("%w: sign in as %s to accept", ErrForbidden, offer.Email)
	}
	if len(password) < MinPasswordLength {
		return SignInResult{}, ErrPasswordTooShort
	}
	hash, err := store.PasswordHash(password)
	if err != nil {
		return SignInResult{}, err
	}
	user, m, err := s.st.AcceptInvitationAsNewUser(ctx, secret, name, hash)
	if err != nil {
		return SignInResult{}, err
	}
	s.emit(ctx, m.OrgID, model.Event{Kind: model.EventAction, Subject: user.Email, Severity: model.Info,
		Actor: user.Email, Message: fmt.Sprintf("%s accepted the invitation as %s", user.Email, offer.Role)})
	return s.afterPassword(ctx, user, ip, userAgent)
}
