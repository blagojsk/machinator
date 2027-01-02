package hub

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
	"github.com/blagojsk/machinator/v2/internal/totp"
)

// The sentences a person is answered with when a second-factor step is
// refused. They are errors so a caller tests them with errors.Is, and their
// text is what the dashboard shows: none of them names a secret, a code or
// which half of a check failed beyond what the sentence says.
var (
	// ErrNoPendingSignIn is returned for a pending sign-in that does not
	// exist, has expired or has ended.
	ErrNoPendingSignIn = errors.New("no pending sign-in")
	// ErrCodeInvalid is returned for a wrong TOTP code, a replayed one and a
	// wrong or used recovery code alike.
	ErrCodeInvalid = errors.New("that code is not valid")
	// ErrSecondStepLocked is returned while wrong codes have locked the
	// second step, or a pending sign-in has all its attempts reserved by
	// requests in flight, to every value, a correct one included.
	ErrSecondStepLocked = errors.New("too many wrong codes; try again later")
	// ErrPasswordWrong is returned when a check under /settings/security is
	// given a password that is not the person's.
	ErrPasswordWrong = errors.New("that password is not right")
	// ErrEnrolmentExpired is returned for a confirm after the unconfirmed
	// secret's ten minutes.
	ErrEnrolmentExpired = errors.New("this enrolment expired; start again")
	// ErrAlreadyEnrolled is returned for starting an enrolment while a
	// second factor is enabled.
	ErrAlreadyEnrolled = errors.New("a second factor is already enabled; replace it instead")
	// ErrNoSecretsKey is returned for starting an enrolment on a hub that
	// has no key to seal the secret under.
	ErrNoSecretsKey = errors.New("this hub has no MACHINATOR_SECRETS_KEY; a second factor cannot be enrolled")
	// ErrTwoFactorRequired is returned for disabling a second factor on a hub
	// that requires one.
	ErrTwoFactorRequired = errors.New("this hub requires a second factor; it cannot be turned off")
	// ErrNotEnrolled is returned for disabling, replacing or renewing the
	// recovery codes of a second factor that is not enabled.
	ErrNotEnrolled = errors.New("a second factor is not enabled")
	// ErrResetIsAPersons is returned when a token asks to reset a second
	// factor: that is a person's judgement that another person is who they
	// say they are, made outside the hub.
	ErrResetIsAPersons = errors.New("resetting a second factor is a person's call, and a token is not a person")
	// ErrResetSelf is returned when an owner asks to reset their own.
	ErrResetSelf = errors.New("use disable or replace for your own second factor")
	// ErrResetByOperator is returned for a member whose second factor an
	// owner may not reset: the platform operator, or a member of another
	// organization too. One sentence for both, so it tells an owner nothing
	// about a member's other organizations.
	ErrResetByOperator = errors.New(
		"this member's second factor is reset by the platform operator, with machinator user reset-two-factor")
)

// The limits of a pending sign-in and an unconfirmed enrolment.
const (
	pendingTTL        = 10 * time.Minute
	pendingMaxWrong   = 5
	enrolmentLifetime = 10 * time.Minute
)

// pendingSignIn is a correct password waiting for its second step. It is held
// in memory by the SHA-256 of its cookie and is not a row in sessions, so
// nothing that resolves a session can ever resolve it.
type pendingSignIn struct {
	userID  string
	expires time.Time
	wrong   int
}

// openPending records a pending sign-in for a user and returns its cookie's
// value, once.
func (s *Service) openPending(userID string) string {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		// crypto/rand does not fail on a platform Go supports; a hub that
		// cannot read it cannot make a session either.
		panic(fmt.Sprintf("hub: read random bytes: %v", err))
	}
	cookie := hex.EncodeToString(raw)
	now := s.now()
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	for key, p := range s.pending {
		if !now.Before(p.expires) {
			delete(s.pending, key)
		}
	}
	s.pending[pendingKey(cookie)] = &pendingSignIn{userID: userID, expires: now.Add(pendingTTL)}
	return cookie
}

// pendingKey is what a pending sign-in is held under: the SHA-256 of its cookie.
func pendingKey(cookie string) string {
	sum := sha256.Sum256([]byte(cookie))
	return hex.EncodeToString(sum[:])
}

// pendingUser resolves a cookie to a live pending sign-in's user id.
func (s *Service) pendingUser(cookie string) (string, bool) {
	if cookie == "" {
		return "", false
	}
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	p, ok := s.pending[pendingKey(cookie)]
	if !ok || !s.now().Before(p.expires) {
		delete(s.pending, pendingKey(cookie))
		return "", false
	}
	return p.userID, true
}

// closePending ends a pending sign-in.
func (s *Service) closePending(cookie string) {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	delete(s.pending, pendingKey(cookie))
}

// reservePending takes one of a pending sign-in's five attempts before the
// value is checked, so parallel requests cannot all verify. It reports gone for
// a pending sign-in that no longer exists and full for one whose attempts are
// all reserved. It ends nothing: those attempts may yet be released, and
// endSpentPending ends a spent one.
func (s *Service) reservePending(cookie string) (reserved, gone bool) {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	p, ok := s.pending[pendingKey(cookie)]
	if !ok {
		return false, true
	}
	if p.wrong >= pendingMaxWrong {
		return false, false
	}
	p.wrong++
	return true, false
}

// releasePending gives back an attempt reserved for a request that was refused
// before its value was checked.
func (s *Service) releasePending(cookie string) {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	if p, ok := s.pending[pendingKey(cookie)]; ok && p.wrong > 0 {
		p.wrong--
	}
}

// endSpentPending ends a pending sign-in whose fifth attempt was wrong.
func (s *Service) endSpentPending(cookie string) {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	if p, ok := s.pending[pendingKey(cookie)]; ok && p.wrong >= pendingMaxWrong {
		delete(s.pending, pendingKey(cookie))
	}
}

// PendingInfo is who a pending sign-in is for and what it is waiting on.
type PendingInfo struct {
	// Email is the user's address: what the second step's rate limit counts under.
	Email string
	// Enrol is true when the user has no second factor, so the next step is
	// an enrolment, and false when it is a code.
	Enrol bool
}

// Pending resolves a pending sign-in cookie. A pending sign-in that is gone or
// expired, or whose user has since been deactivated, is ErrNoPendingSignIn.
func (s *Service) Pending(ctx context.Context, cookie string) (PendingInfo, error) {
	user, err := s.pendingUserRow(ctx, cookie)
	if err != nil {
		return PendingInfo{}, err
	}
	return PendingInfo{Email: user.Email, Enrol: !user.TwoFactor}, nil
}

// pendingUserRow is the user a pending sign-in is for, current as of now.
func (s *Service) pendingUserRow(ctx context.Context, cookie string) (model.User, error) {
	id, ok := s.pendingUser(cookie)
	if !ok {
		return model.User{}, ErrNoPendingSignIn
	}
	user, err := s.st.UserByID(ctx, id)
	if err != nil {
		return model.User{}, err
	}
	if !user.Active {
		s.closePending(cookie)
		return model.User{}, ErrNoPendingSignIn
	}
	return user, nil
}

// SecondStep completes a pending sign-in with a code. A value of exactly six
// digits is a TOTP code and anything else is tried as a recovery code. It
// returns the session cookie's value, once. The checks run in this order and
// stop at the first refusal, so nothing is consumed by a request that was
// refused: the pending sign-in, the user, the lock, then the value. The
// attempt is reserved, on the pending sign-in and on the user, before the
// value is checked, so parallel requests cannot verify more than the budget.
func (s *Service) SecondStep(ctx context.Context, cookie, code, ip, userAgent string) (string, error) {
	user, err := s.pendingUserRow(ctx, cookie)
	if err != nil {
		return "", err
	}
	if !user.TwoFactor {
		return "", ErrNoPendingSignIn
	}
	if reserved, gone := s.reservePending(cookie); !reserved {
		if gone {
			return "", ErrNoPendingSignIn
		}
		// Its five attempts are all in flight; they may yet be released, so it stays.
		return "", ErrSecondStepLocked
	}
	now := s.now()
	failures, until, reserved, err := s.st.ReserveTwoFactorAttempt(ctx, user.ID, now)
	if err != nil || !reserved {
		s.releasePending(cookie)
		if err != nil {
			return "", err
		}
		return "", ErrSecondStepLocked
	}
	ok, err := s.takeCode(ctx, user.ID, code, now, true)
	if err != nil {
		s.releaseAttempt(ctx, cookie, user.ID, failures)
		return "", err
	}
	if !ok {
		s.log.Warn("hub: second factor refused", "email", user.Email, "ip", ip)
		s.endSpentPending(cookie)
		if failures%5 == 0 && until.After(now) {
			s.log.Warn("hub: second factor locked", "email", user.Email, "failures", failures, "until", until)
			s.emitLocked(ctx, user, until, failures)
		}
		return "", ErrCodeInvalid
	}
	if err := s.st.ClearTwoFactorFailures(ctx, user.ID); err != nil {
		s.releaseAttempt(ctx, cookie, user.ID, failures)
		return "", err
	}
	secret, err := s.st.CreateSession(ctx, user.ID, SessionTTL, ip, userAgent)
	if err != nil {
		// The count is already cleared, so the person holds no reservation to give back.
		s.releasePending(cookie)
		return "", err
	}
	s.closePending(cookie)
	return secret, nil
}

// releaseAttempt gives back both reservations of a request whose value could
// not be checked because the store failed, so store errors spend neither the
// pending sign-in's attempts nor the person's.
func (s *Service) releaseAttempt(ctx context.Context, cookie, userID string, failures int) {
	s.releasePending(cookie)
	if err := s.st.ReleaseTwoFactorAttempt(context.WithoutCancel(ctx), userID, failures); err != nil {
		s.log.Warn("hub: second factor attempt not released", "user", userID, "err", err)
	}
}

// emitLocked writes the two_factor_locked event in every organization the
// user belongs to, or in the default one for a user who belongs to none.
func (s *Service) emitLocked(ctx context.Context, user model.User, until time.Time, failures int) {
	for _, orgID := range s.orgsOf(ctx, user.ID) {
		s.emit(ctx, orgID, model.Event{
			Kind:    model.EventTwoFactorLocked,
			Subject: user.Email,
			Message: fmt.Sprintf("second factor locked until %s after %d wrong codes",
				until.UTC().Format(time.RFC3339), failures),
			Severity: model.Warning,
		})
	}
}

// orgsOf is where an event about one user is written: each organization they
// belong to, and the default one when they belong to none.
func (s *Service) orgsOf(ctx context.Context, userID string) []string {
	memberships, err := s.st.MembershipsForUser(ctx, userID)
	if err != nil {
		s.log.Error("hub: read memberships", "error", err)
		return []string{store.DefaultOrgID}
	}
	if len(memberships) == 0 {
		return []string{store.DefaultOrgID}
	}
	ids := make([]string, 0, len(memberships))
	for _, m := range memberships {
		ids = append(ids, m.Organization.ID)
	}
	return ids
}

// takeCode checks a value against a user's second factor and, when it is good,
// uses it up: a TOTP step is recorded and a recovery code is marked used, each
// in one statement, so two requests with one value cannot both pass. It
// reports false for a value that is not good and an error only for a failure
// that is not the person's. recovery says whether a recovery code is
// accepted too.
func (s *Service) takeCode(ctx context.Context, userID, input string, now time.Time, recovery bool) (bool, error) {
	if digits, ok := totp.Normalize(input); ok {
		secret, err := s.secretOf(ctx, userID)
		if err != nil {
			return false, err
		}
		step, ok := totp.Verify(secret, digits, now)
		if !ok {
			return false, nil
		}
		return s.st.AcceptTOTPStep(ctx, userID, step)
	}
	if !recovery {
		return false, nil
	}
	code, ok := totp.NormalizeRecoveryCode(input)
	if !ok {
		return false, nil
	}
	return s.st.UseRecoveryCode(ctx, userID, code, now)
}

// secretOf opens a user's stored secret.
func (s *Service) secretOf(ctx context.Context, userID string) (string, error) {
	secret, err := s.st.TOTPSecret(ctx, userID)
	if errors.Is(err, store.ErrNoSecretsKey) {
		return "", ErrNoSecretsKey
	}
	return secret, err
}

// Enrolment is what starting an enrolment shows, once.
type Enrolment struct {
	// Secret is the base32 secret.
	Secret string
	// URI is the otpauth:// URI of it.
	URI string
}

// StartEnrolment starts a signed-in person's enrolment, after their password.
func (s *Service) StartEnrolment(ctx context.Context, v Viewer, password string) (Enrolment, error) {
	if !s.st.HasSecretsKey() {
		return Enrolment{}, ErrNoSecretsKey
	}
	if err := s.checkPassword(ctx, v.User, password); err != nil {
		return Enrolment{}, err
	}
	return s.startEnrolment(ctx, v.User)
}

// StartPendingEnrolment starts the enrolment a pending sign-in is waiting on.
// The password was typed a moment ago, so it is not asked for again.
func (s *Service) StartPendingEnrolment(ctx context.Context, cookie string) (Enrolment, error) {
	user, err := s.pendingUserRow(ctx, cookie)
	if err != nil {
		return Enrolment{}, err
	}
	if user.TwoFactor {
		return Enrolment{}, ErrNoPendingSignIn
	}
	if !s.st.HasSecretsKey() {
		return Enrolment{}, ErrNoSecretsKey
	}
	return s.startEnrolment(ctx, user)
}

// startEnrolment makes a secret, stores it sealed and unconfirmed, and says
// what to show.
func (s *Service) startEnrolment(ctx context.Context, user model.User) (Enrolment, error) {
	secret, err := totp.NewSecret()
	if err != nil {
		return Enrolment{}, err
	}
	err = s.st.StartTOTPEnrolment(ctx, user.ID, secret, s.now())
	switch {
	case errors.Is(err, store.ErrTwoFactorEnabled):
		return Enrolment{}, ErrAlreadyEnrolled
	case errors.Is(err, store.ErrNoSecretsKey):
		return Enrolment{}, ErrNoSecretsKey
	case err != nil:
		return Enrolment{}, err
	}
	s.log.Info("hub: second factor enrolment started", "email", user.Email)
	return Enrolment{Secret: secret, URI: totp.URI(totp.Issuer(s.publicURL), user.Email, secret)}, nil
}

// ConfirmEnrolment enables a signed-in person's second factor with a code made
// from the secret they were shown, ends every session they hold but the one
// whose cookie value is keepSession, and returns the recovery codes, once.
func (s *Service) ConfirmEnrolment(ctx context.Context, v Viewer, keepSession, code string) ([]string, error) {
	return s.confirmEnrolment(ctx, v.User, code, keepSession)
}

// ConfirmPendingEnrolment confirms the enrolment a pending sign-in is waiting
// on, ends every session the user already holds, and opens the session. It
// returns the session cookie's value and the recovery codes, once.
func (s *Service) ConfirmPendingEnrolment(ctx context.Context, cookie, code, ip, userAgent string) (string, []string, error) {
	user, err := s.pendingUserRow(ctx, cookie)
	if err != nil {
		return "", nil, err
	}
	if user.TwoFactor {
		return "", nil, ErrNoPendingSignIn
	}
	codes, err := s.confirmEnrolment(ctx, user, code, "")
	if err != nil {
		return "", nil, err
	}
	secret, err := s.st.CreateSession(ctx, user.ID, SessionTTL, ip, userAgent)
	if err != nil {
		return "", nil, err
	}
	s.closePending(cookie)
	return secret, codes, nil
}

// confirmEnrolment is the check the two doors share: the secret is unconfirmed
// and under ten minutes old, the code is made from it, and its step is new.
// Confirming ends every session the user holds but keepSession.
func (s *Service) confirmEnrolment(ctx context.Context, user model.User, input, keepSession string) ([]string, error) {
	tf, err := s.st.TwoFactorOf(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	if tf.Enabled {
		return nil, ErrAlreadyEnrolled
	}
	now := s.now()
	if !tf.HasSecret || tf.StartedAt.IsZero() || now.After(tf.StartedAt.Add(enrolmentLifetime)) {
		if tf.HasSecret {
			if err := s.st.ClearUnconfirmedTOTP(ctx, user.ID); err != nil {
				return nil, err
			}
		}
		return nil, ErrEnrolmentExpired
	}
	secret, err := s.secretOf(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	digits, ok := totp.Normalize(input)
	if !ok {
		s.log.Warn("hub: second factor confirmation refused", "email", user.Email)
		return nil, ErrCodeInvalid
	}
	step, ok := totp.Verify(secret, digits, now)
	if !ok || step <= tf.LastStep {
		s.log.Warn("hub: second factor confirmation refused", "email", user.Email)
		return nil, ErrCodeInvalid
	}
	codes, err := totp.NewRecoveryCodes()
	if err != nil {
		return nil, err
	}
	if err := s.st.ConfirmTOTP(ctx, user.ID, step, codes, keepSession); err != nil {
		switch {
		case errors.Is(err, store.ErrCodeRefused):
			return nil, ErrCodeInvalid
		case errors.Is(err, store.ErrNoSecretsKey):
			return nil, ErrNoSecretsKey
		}
		return nil, err
	}
	s.log.Info("hub: second factor enabled", "email", user.Email)
	return shown(codes), nil
}

// shown is a set of recovery codes as a person reads them.
func shown(codes []string) []string {
	out := make([]string, 0, len(codes))
	for _, code := range codes {
		out = append(out, totp.FormatRecoveryCode(code))
	}
	return out
}

// checkPassword is the password half of every check under /settings/security.
// A wrong one is logged at warn, never with the value.
func (s *Service) checkPassword(ctx context.Context, user model.User, password string) error {
	if _, err := s.st.AuthenticateUser(ctx, user.Email, password); err != nil {
		s.log.Warn("hub: password refused under the security page", "email", user.Email)
		return ErrPasswordWrong
	}
	return nil
}

// checkOwnFactor is the check disable, replace and new recovery codes share,
// in the order that spends nothing on a request that is refused: the second
// factor exists, the password, then the code.
func (s *Service) checkOwnFactor(ctx context.Context, v Viewer, password, code string, recovery bool) error {
	if !v.User.TwoFactor {
		tf, err := s.st.TwoFactorOf(ctx, v.User.ID)
		if err != nil {
			return err
		}
		if !tf.Enabled {
			return ErrNotEnrolled
		}
	}
	if err := s.checkPassword(ctx, v.User, password); err != nil {
		return err
	}
	ok, err := s.takeCode(ctx, v.User.ID, code, s.now(), recovery)
	if err != nil {
		return err
	}
	if !ok {
		s.log.Warn("hub: code refused under the security page", "email", v.User.Email)
		return ErrCodeInvalid
	}
	return nil
}

// DisableTwoFactor clears a signed-in person's second factor, given their
// password and a current code or an unused recovery code. A hub that requires
// a second factor refuses it before looking at anything.
func (s *Service) DisableTwoFactor(ctx context.Context, v Viewer, password, code string) error {
	if s.requireTwoFactor {
		return ErrTwoFactorRequired
	}
	if err := s.checkOwnFactor(ctx, v, password, code, true); err != nil {
		return err
	}
	if err := s.st.ClearTwoFactor(ctx, v.User.ID, false); err != nil {
		return err
	}
	s.log.Info("hub: second factor disabled", "email", v.User.Email)
	return nil
}

// ReplaceTwoFactor clears a signed-in person's second factor and ends every
// session they hold, the one making the request included: they sign in again
// and, on a hub that requires a second factor, enrol before they get a session.
func (s *Service) ReplaceTwoFactor(ctx context.Context, v Viewer, password, code string) error {
	if err := s.checkOwnFactor(ctx, v, password, code, true); err != nil {
		return err
	}
	if err := s.st.ClearTwoFactor(ctx, v.User.ID, true); err != nil {
		return err
	}
	s.log.Info("hub: second factor replaced", "email", v.User.Email)
	return nil
}

// NewRecoveryCodes replaces all ten of a signed-in person's recovery codes,
// given their password and a current TOTP code, and returns the new ones once.
func (s *Service) NewRecoveryCodes(ctx context.Context, v Viewer, password, code string) ([]string, error) {
	if err := s.checkOwnFactor(ctx, v, password, code, false); err != nil {
		return nil, err
	}
	codes, err := totp.NewRecoveryCodes()
	if err != nil {
		return nil, err
	}
	if err := s.st.ReplaceRecoveryCodes(ctx, v.User.ID, codes); err != nil {
		return nil, err
	}
	s.log.Info("hub: recovery codes renewed", "email", v.User.Email)
	return shown(codes), nil
}

// SecurityMember is one row of the owner's list.
type SecurityMember struct {
	Email   string
	Name    string
	Role    model.Role
	Enabled bool
	// CanReset is true for a member an owner may try to reset: one who has a
	// second factor and is not the owner.
	CanReset bool
	// ID is what the reset's route names.
	ID string
}

// SecurityView is what /settings/security shows the signed-in person.
type SecurityView struct {
	// Enabled is whether their second factor is enabled.
	Enabled bool
	// Unused is how many recovery codes are still good.
	Unused int
	// Required is whether this hub requires a second factor of everyone.
	Required bool
	// Available is whether this hub has the key an enrolment needs.
	Available bool
	// Unconfirmed is whether an enrolment was started and can still be
	// confirmed: the secret is stored and not yet ten minutes old.
	Unconfirmed bool
	// Members is the owner's list; nil for anybody who is not one.
	Members []SecurityMember
}

// Security reads the security page: their own second factor, and an owner's
// list of the organization's members. The platform operator sees no list.
func (s *Service) Security(ctx context.Context, v Viewer) (SecurityView, error) {
	tf, err := s.st.TwoFactorOf(ctx, v.User.ID)
	if err != nil {
		return SecurityView{}, err
	}
	unused, err := s.st.UnusedRecoveryCodes(ctx, v.User.ID)
	if err != nil {
		return SecurityView{}, err
	}
	view := SecurityView{
		Enabled: tf.Enabled, Unused: unused, Required: s.requireTwoFactor, Available: s.st.HasSecretsKey(),
		Unconfirmed: tf.HasSecret && !tf.Enabled && !s.now().After(tf.StartedAt.Add(enrolmentLifetime)),
	}
	if v.Role != model.RoleOwner || v.User.IsAdmin || v.Current.ID == "" {
		return view, nil
	}
	members, err := s.st.MembersWithTwoFactor(ctx, v.Current.ID)
	if err != nil {
		return SecurityView{}, err
	}
	view.Members = make([]SecurityMember, 0, len(members))
	for _, m := range members {
		view.Members = append(view.Members, SecurityMember{
			ID: m.User.ID, Email: m.User.Email, Name: m.User.Name, Role: m.Role, Enabled: m.User.TwoFactor,
			CanReset: m.User.TwoFactor && m.User.ID != v.User.ID,
		})
	}
	return view, nil
}

// ResetMemberTwoFactor clears another member's second factor and ends their
// sessions, as the owner of the principal's organization, and records an
// action event naming the owner. It reports whether anything was reset: a
// member with no second factor writes nothing. It is a person's call, never a
// token's. The rows of the organizations spec's table are checked in order.
func (s *Service) ResetMemberTwoFactor(ctx context.Context, p model.Principal, userID string) (bool, error) {
	if p.User == nil {
		return false, ErrResetIsAPersons
	}
	member, _, err := s.st.MemberOf(ctx, p.OrgID, userID)
	if err != nil {
		return false, err
	}
	if p.Role != model.RoleOwner {
		return false, fmt.Errorf("%w: resetting a second factor is for owners", ErrForbidden)
	}
	if member.ID == p.User.ID {
		return false, ErrResetSelf
	}
	if member.IsAdmin {
		return false, ErrResetByOperator
	}
	memberships, err := s.st.CountMemberships(ctx, member.ID)
	if err != nil {
		return false, err
	}
	if memberships > 1 {
		return false, ErrResetByOperator
	}
	tf, err := s.st.TwoFactorOf(ctx, member.ID)
	if err != nil {
		return false, err
	}
	if !tf.Enabled && !tf.HasSecret {
		return false, nil
	}
	if err := s.st.ClearTwoFactor(ctx, member.ID, true); err != nil {
		return false, err
	}
	s.emit(ctx, p.OrgID, model.Event{
		Kind:     model.EventAction,
		Subject:  member.Email,
		Message:  "second factor reset for " + member.Email,
		Severity: model.Info,
		Actor:    p.Actor(),
	})
	return true, nil
}

// ResetTwoFactorByEmail clears one user's second factor and ends their
// sessions, on the platform operator's say-so at a prompt on the hub's own
// host, and records an action event naming actor: one in each organization the
// user belongs to, or in the default one for a user who belongs to none. It
// reports whether anything was reset; a user with no second factor writes
// nothing. An unknown email wraps store.ErrNotFound.
func (s *Service) ResetTwoFactorByEmail(ctx context.Context, email, actor string) (bool, error) {
	user, err := s.st.UserByEmail(ctx, email)
	if err != nil {
		return false, err
	}
	tf, err := s.st.TwoFactorOf(ctx, user.ID)
	if err != nil {
		return false, err
	}
	if !tf.Enabled && !tf.HasSecret {
		return false, nil
	}
	if err := s.st.ClearTwoFactor(ctx, user.ID, true); err != nil {
		return false, err
	}
	for _, orgID := range s.orgsOf(ctx, user.ID) {
		s.emit(ctx, orgID, model.Event{
			Kind:     model.EventAction,
			Subject:  user.Email,
			Message:  "second factor reset for " + user.Email,
			Severity: model.Info,
			Actor:    actor,
		})
	}
	return true, nil
}

// RequireTwoFactor reports whether this hub requires a second factor of every
// person who signs in to the dashboard.
func (s *Service) RequireTwoFactor() bool { return s.requireTwoFactor }
