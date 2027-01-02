package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// Users, memberships, invitations and sessions sit above tenancy: they are
// what an organization is scoped *by*, so they hang off Store itself, carry
// no org_id of their own beyond the membership that joins them, and no
// row-level security policy applies to them.

const userColumns = `id, email, name, is_admin, active, created_at, totp_enabled`

// ErrInactive is what a deactivated user's sign-in wraps. It is separate from
// the generic failure only so the hub can log the difference; what reaches a
// visitor is the same sentence either way.
var ErrInactive = errors.New("user is not active")

// NewUser is what CreateUser is given. The password is not among the fields:
// CreateUser generates one and returns it once, the way AddHost and
// CreateToken return their secrets, so there is no path by which a password
// somebody typed at a shell prompt ends up in a history file.
type NewUser struct {
	Email   string
	Name    string
	IsAdmin bool
}

// CreateUser adds a person who can sign in to the dashboard and returns them
// with the password to give them. The password is returned exactly once: only
// its PBKDF2 hash is stored.
func (s *Store) CreateUser(ctx context.Context, u NewUser) (model.User, string, error) {
	email := normalEmail(u.Email)
	if email == "" {
		return model.User{}, "", errors.New("store: email is required")
	}
	var taken int
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM users WHERE email = $1`, email).Scan(&taken); err != nil {
		return model.User{}, "", fmt.Errorf("store: create user %q: %w", email, err)
	}
	if taken > 0 {
		return model.User{}, "", fmt.Errorf("store: user %q already exists", email)
	}
	password, err := generatePassword()
	if err != nil {
		return model.User{}, "", err
	}
	hash, err := hashPassword(password)
	if err != nil {
		return model.User{}, "", err
	}
	id, err := s.freeID(ctx, `SELECT COUNT(*) FROM users WHERE id = $1`)
	if err != nil {
		return model.User{}, "", fmt.Errorf("store: create user %q: %w", email, err)
	}
	created := s.now()
	const q = `INSERT INTO users (id, email, name, password_hash, is_admin, active, created_at)
		VALUES ($1, $2, $3, $4, $5, TRUE, $6)`
	if _, err := s.pool.Exec(ctx, q, id, email, strings.TrimSpace(u.Name), hash, u.IsAdmin, created); err != nil {
		return model.User{}, "", fmt.Errorf("store: create user %q: %w", email, err)
	}
	return model.User{
		ID: id, Email: email, Name: strings.TrimSpace(u.Name),
		IsAdmin: u.IsAdmin, Active: true, CreatedAt: created,
	}, password, nil
}

// UserByEmail returns the user who signs in with this email.
func (s *Store) UserByEmail(ctx context.Context, email string) (model.User, error) {
	q := `SELECT ` + userColumns + ` FROM users WHERE email = $1`
	u, err := scanUser(s.pool.QueryRow(ctx, q, normalEmail(email)))
	if notFound(err) {
		return model.User{}, fmt.Errorf("store: user %q: %w", email, ErrNotFound)
	}
	if err != nil {
		return model.User{}, fmt.Errorf("store: user %q: %w", email, err)
	}
	return u, nil
}

// AuthenticateUser resolves an email and password to the user who holds them.
//
// Every failure -- an unknown email, a wrong password, a deactivated user --
// wraps the same error, and the password is verified even when the email
// matched nothing, so that the time a wrong sign-in takes says nothing about
// whether the account exists.
func (s *Store) AuthenticateUser(ctx context.Context, email, password string) (model.User, error) {
	const q = `SELECT ` + userColumns + `, password_hash FROM users WHERE email = $1`
	var u model.User
	var hash string
	err := s.pool.QueryRow(ctx, q, normalEmail(email)).
		Scan(&u.ID, &u.Email, &u.Name, &u.IsAdmin, &u.Active, &u.CreatedAt, &u.TwoFactor, &hash)
	switch {
	case notFound(err):
		// A hash of the right shape and the wrong salt, so the work done for
		// an email nobody holds is the work done for one somebody does.
		hash = decoyHash()
	case err != nil:
		return model.User{}, fmt.Errorf("store: authenticate %q: %w", email, err)
	}
	if !verifyPassword(hash, password) {
		return model.User{}, errBadPassword
	}
	if !u.Active {
		return model.User{}, fmt.Errorf("%w: %w", errBadPassword, ErrInactive)
	}
	return u, nil
}

// decoyHash is a valid encoding of a password nobody can present: the key is
// 32 zero bytes, which no derivation of a random salt produces. It carries the
// count new hashes are made with, so the decoy costs what a real sign-in
// costs. See AuthenticateUser for why the work is done at all.
func decoyHash() string {
	return passwordScheme + "$" + strconv.Itoa(passwordIterations) +
		"$00000000000000000000000000000000" +
		"$0000000000000000000000000000000000000000000000000000000000000000"
}

// OrganizationMembership is one organization a user belongs to, with the role
// they hold in it. It is what the dashboard's organization switcher lists and
// what decides which organization a page reads through.
type OrganizationMembership struct {
	Organization model.Organization
	Role         model.Role
}

// MembershipsForUser returns the organizations a user belongs to, sorted by
// name. A platform admin who is a member of none gets an empty list, which is
// not an error: the admin page is what they are here for.
func (s *Store) MembershipsForUser(ctx context.Context, userID string) ([]OrganizationMembership, error) {
	q := `SELECT ` + columnsOf("o", organizationColumns) + `, m.role
		FROM memberships m JOIN organizations o ON o.id = m.org_id
		WHERE m.user_id = $1 ORDER BY o.name`
	rows, err := s.pool.Query(ctx, q, userID)
	if err != nil {
		return nil, fmt.Errorf("store: memberships for user %q: %w", userID, err)
	}
	defer rows.Close()
	out := make([]OrganizationMembership, 0)
	for rows.Next() {
		var m OrganizationMembership
		var disabledAt *time.Time
		var role string
		if err := rows.Scan(&m.Organization.ID, &m.Organization.Name, &m.Organization.CreatedAt,
			&m.Organization.PlanID, &disabledAt, &role); err != nil {
			return nil, fmt.Errorf("store: memberships for user %q: %w", userID, err)
		}
		m.Organization.DisabledAt = timeOf(disabledAt)
		m.Role = model.Role(role)
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: memberships for user %q: %w", userID, err)
	}
	return out, nil
}

// MemberByEmailOrID finds a member of the organization by user id or by email. A user who is not a member, or does not
// exist, is [ErrNotFound]: the organization cannot tell the two apart for anyone outside it.
func (s *Store) MemberByEmailOrID(ctx context.Context, orgID, idOrEmail string) (model.User, error) {
	q := `SELECT ` + columnsOf("u", userColumns) + ` FROM users u
		JOIN memberships m ON m.user_id = u.id
		WHERE m.org_id = $1 AND (u.id = $2 OR u.email = $3)`
	u, err := scanUser(s.pool.QueryRow(ctx, q, orgID, idOrEmail, normalEmail(idOrEmail)))
	if notFound(err) {
		return model.User{}, fmt.Errorf("store: member %q: %w", idOrEmail, ErrNotFound)
	}
	if err != nil {
		return model.User{}, fmt.Errorf("store: member %q: %w", idOrEmail, err)
	}
	return u, nil
}

// OrganizationMembers returns the organization's members with their roles, sorted by email.
func (s *Store) OrganizationMembers(ctx context.Context, orgID string) ([]OrganizationMember, error) {
	q := `SELECT ` + columnsOf("u", userColumns) + `, m.role FROM users u
		JOIN memberships m ON m.user_id = u.id WHERE m.org_id = $1 ORDER BY u.email`
	rows, err := s.pool.Query(ctx, q, orgID)
	if err != nil {
		return nil, fmt.Errorf("store: organization members: %w", err)
	}
	defer rows.Close()
	out := make([]OrganizationMember, 0)
	for rows.Next() {
		var m OrganizationMember
		var role string
		var u model.User
		if err := rows.Scan(&u.ID, &u.Email, &u.Name, &u.IsAdmin, &u.Active, &u.CreatedAt, &u.TwoFactor, &role); err != nil {
			return nil, fmt.Errorf("store: organization members: %w", err)
		}
		m.User, m.Role = u, model.Role(role)
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: organization members: %w", err)
	}
	return out, nil
}

// OrganizationMember is one member of an organization and the role they hold there.
type OrganizationMember struct {
	User model.User
	Role model.Role
}

// AddMembership gives a user a role in an organization, replacing whatever
// role they had there.
func (s *Store) AddMembership(ctx context.Context, orgID, userID string, role model.Role) (model.Membership, error) {
	if !role.Valid() {
		return model.Membership{}, fmt.Errorf("store: unknown role %q", role)
	}
	created := s.now()
	const q = `INSERT INTO memberships (org_id, user_id, role, created_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (org_id, user_id) DO UPDATE SET role = EXCLUDED.role`
	if _, err := s.pool.Exec(ctx, q, orgID, userID, string(role), created); err != nil {
		return model.Membership{}, fmt.Errorf("store: add membership: %w", err)
	}
	return model.Membership{OrgID: orgID, UserID: userID, Role: role, CreatedAt: created}, nil
}

// ErrWrongInvitee is what [Store.AcceptInvitationAsUser] returns for a user whose email is not the one the invitation
// was addressed to. The link proves a mailbox, and only that mailbox's owner may use it.
var ErrWrongInvitee = errors.New("invitation is for another address")

// PasswordHash is the string users.password_hash holds for a password, made the way sign-in compares it.
func PasswordHash(password string) (string, error) { return hashPassword(password) }

// CreateInvitation offers a membership to an email address and returns the secret its acceptance link carries,
// once. An invitation already outstanding for the same organization and email is deleted in the same transaction,
// so an address holds at most one live link.
func (s *Store) CreateInvitation(ctx context.Context, orgID, email string, role model.Role, ttl time.Duration) (model.Invitation, string, error) {
	email = normalEmail(email)
	if email == "" {
		return model.Invitation{}, "", errors.New("store: email is required")
	}
	if !role.Valid() {
		return model.Invitation{}, "", fmt.Errorf("store: unknown role %q", role)
	}
	if ttl <= 0 {
		return model.Invitation{}, "", errors.New("store: invitation needs a lifetime")
	}
	secret, err := randomHex(16)
	if err != nil {
		return model.Invitation{}, "", err
	}
	id, err := s.freeID(ctx, `SELECT COUNT(*) FROM invitations WHERE id = $1`)
	if err != nil {
		return model.Invitation{}, "", fmt.Errorf("store: create invitation: %w", err)
	}
	expires := stored(s.now().Add(ttl))
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return model.Invitation{}, "", fmt.Errorf("store: create invitation: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	const replace = `DELETE FROM invitations WHERE org_id = $1 AND email = $2 AND accepted_at IS NULL`
	if _, err := tx.Exec(ctx, replace, orgID, email); err != nil {
		return model.Invitation{}, "", fmt.Errorf("store: create invitation: %w", err)
	}
	const q = `INSERT INTO invitations (id, org_id, email, role, token_hash, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6)`
	if _, err := tx.Exec(ctx, q, id, orgID, email, string(role), hashSecret(secret), expires); err != nil {
		return model.Invitation{}, "", fmt.Errorf("store: create invitation: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return model.Invitation{}, "", fmt.Errorf("store: create invitation: %w", err)
	}
	return model.Invitation{ID: id, OrgID: orgID, Email: email, Role: role, ExpiresAt: expires}, secret, nil
}

const invitationColumns = `id, org_id, email, role, expires_at, accepted_at`

func scanInvitation(sc scanner) (model.Invitation, error) {
	var inv model.Invitation
	var role string
	var accepted *time.Time
	if err := sc.Scan(&inv.ID, &inv.OrgID, &inv.Email, &role, &inv.ExpiresAt, &accepted); err != nil {
		return model.Invitation{}, err
	}
	inv.Role = model.Role(role)
	inv.AcceptedAt = timeOf(accepted)
	return inv, nil
}

// InvitationBySecret finds the live invitation a link's secret names. An expired, accepted or unknown one is
// [ErrNotFound], all three the same.
func (s *Store) InvitationBySecret(ctx context.Context, secret string) (model.Invitation, error) {
	q := `SELECT ` + invitationColumns + ` FROM invitations
		WHERE token_hash = $1 AND accepted_at IS NULL AND expires_at > $2`
	inv, err := scanInvitation(s.pool.QueryRow(ctx, q, hashSecret(secret), s.now()))
	if notFound(err) {
		return model.Invitation{}, fmt.Errorf("store: invitation: %w", ErrNotFound)
	}
	if err != nil {
		return model.Invitation{}, fmt.Errorf("store: invitation: %w", err)
	}
	return inv, nil
}

// Invitations returns the organization's invitations that are neither accepted nor expired, sorted by email.
func (s *Store) Invitations(ctx context.Context, orgID string) ([]model.Invitation, error) {
	q := `SELECT ` + invitationColumns + ` FROM invitations
		WHERE org_id = $1 AND accepted_at IS NULL AND expires_at > $2 ORDER BY email`
	rows, err := s.pool.Query(ctx, q, orgID, s.now())
	if err != nil {
		return nil, fmt.Errorf("store: list invitations: %w", err)
	}
	defer rows.Close()
	out := make([]model.Invitation, 0)
	for rows.Next() {
		inv, err := scanInvitation(rows)
		if err != nil {
			return nil, fmt.Errorf("store: list invitations: %w", err)
		}
		out = append(out, inv)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list invitations: %w", err)
	}
	return out, nil
}

// DeleteInvitation revokes an outstanding invitation of the organization. One that is not there, is accepted, or
// belongs to another organization is [ErrNotFound].
func (s *Store) DeleteInvitation(ctx context.Context, orgID, id string) error {
	const q = `DELETE FROM invitations WHERE org_id = $1 AND id = $2 AND accepted_at IS NULL`
	tag, err := s.pool.Exec(ctx, q, orgID, id)
	if err != nil {
		return fmt.Errorf("store: delete invitation: %w", err)
	}
	return checkAffected(tag, "store: delete invitation")
}

// acceptTx is what both accept methods share: lock the live invitation the secret names, run join inside the
// transaction, and stamp it. An expired, used or unknown secret is [ErrNotFound].
func (s *Store) acceptTx(ctx context.Context, secret string, join func(pgx.Tx, model.Invitation, time.Time) (model.Membership, error)) (model.Membership, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return model.Membership{}, fmt.Errorf("store: accept invitation: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	now := s.now()
	q := `SELECT ` + invitationColumns + ` FROM invitations
		WHERE token_hash = $1 AND accepted_at IS NULL AND expires_at > $2 FOR UPDATE`
	inv, err := scanInvitation(tx.QueryRow(ctx, q, hashSecret(secret), now))
	if notFound(err) {
		return model.Membership{}, fmt.Errorf("store: invitation: %w", ErrNotFound)
	}
	if err != nil {
		return model.Membership{}, fmt.Errorf("store: accept invitation: %w", err)
	}
	m, err := join(tx, inv, now)
	if err != nil {
		return model.Membership{}, err
	}
	const mark = `UPDATE invitations SET accepted_at = $1 WHERE id = $2 AND accepted_at IS NULL`
	tag, err := tx.Exec(ctx, mark, now, inv.ID)
	if err != nil {
		return model.Membership{}, fmt.Errorf("store: accept invitation: %w", err)
	}
	if err := checkAffected(tag, "store: accept invitation"); err != nil {
		return model.Membership{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return model.Membership{}, fmt.Errorf("store: accept invitation: %w", err)
	}
	return m, nil
}

// AcceptInvitationAsNewUser creates the user an invitation was addressed to, at the invitation's email, with
// passwordHash from [PasswordHash], and their membership at the invited role, and stamps the invitation, in one
// transaction. An email that already has a user is [ErrEmailTaken] and writes nothing.
func (s *Store) AcceptInvitationAsNewUser(ctx context.Context, secret, name, passwordHash string) (model.User, model.Membership, error) {
	userID, err := s.freeID(ctx, `SELECT COUNT(*) FROM users WHERE id = $1`)
	if err != nil {
		return model.User{}, model.Membership{}, fmt.Errorf("store: accept invitation: %w", err)
	}
	var user model.User
	m, err := s.acceptTx(ctx, secret, func(tx pgx.Tx, inv model.Invitation, now time.Time) (model.Membership, error) {
		var taken int
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM users WHERE email = $1`, inv.Email).Scan(&taken); err != nil {
			return model.Membership{}, fmt.Errorf("store: accept invitation: %w", err)
		}
		if taken > 0 {
			return model.Membership{}, ErrEmailTaken
		}
		name = strings.TrimSpace(name)
		const insertUser = `INSERT INTO users (id, email, name, password_hash, is_admin, active, created_at)
			VALUES ($1, $2, $3, $4, FALSE, TRUE, $5)`
		if _, err := tx.Exec(ctx, insertUser, userID, inv.Email, name, passwordHash, now); err != nil {
			return model.Membership{}, fmt.Errorf("store: accept invitation: %w", err)
		}
		user = model.User{ID: userID, Email: inv.Email, Name: name, Active: true, CreatedAt: now}
		return insertMembership(ctx, tx, inv, userID, now)
	})
	if err != nil {
		return model.User{}, model.Membership{}, err
	}
	return user, m, nil
}

// AcceptInvitationAsUser gives an existing user the membership an invitation offers and stamps it. The user's email
// must be the invitation's, or the answer is [ErrWrongInvitee] and nothing is written. A user who is already a
// member keeps their role.
func (s *Store) AcceptInvitationAsUser(ctx context.Context, secret, userID string) (model.Membership, error) {
	return s.acceptTx(ctx, secret, func(tx pgx.Tx, inv model.Invitation, now time.Time) (model.Membership, error) {
		var email string
		err := tx.QueryRow(ctx, `SELECT email FROM users WHERE id = $1`, userID).Scan(&email)
		if notFound(err) {
			return model.Membership{}, fmt.Errorf("store: accept invitation: user: %w", ErrNotFound)
		}
		if err != nil {
			return model.Membership{}, fmt.Errorf("store: accept invitation: %w", err)
		}
		if email != inv.Email {
			return model.Membership{}, ErrWrongInvitee
		}
		return insertMembership(ctx, tx, inv, userID, now)
	})
}

// insertMembership writes the membership an invitation offers and returns what the table holds afterwards, which is
// the existing row when the person was already a member.
func insertMembership(ctx context.Context, tx pgx.Tx, inv model.Invitation, userID string, now time.Time) (model.Membership, error) {
	const insert = `INSERT INTO memberships (org_id, user_id, role, created_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (org_id, user_id) DO NOTHING`
	if _, err := tx.Exec(ctx, insert, inv.OrgID, userID, string(inv.Role), now); err != nil {
		return model.Membership{}, fmt.Errorf("store: accept invitation: %w", err)
	}
	m := model.Membership{OrgID: inv.OrgID, UserID: userID}
	var role string
	const read = `SELECT role, created_at FROM memberships WHERE org_id = $1 AND user_id = $2`
	if err := tx.QueryRow(ctx, read, inv.OrgID, userID).Scan(&role, &m.CreatedAt); err != nil {
		return model.Membership{}, fmt.Errorf("store: accept invitation: %w", err)
	}
	m.Role = model.Role(role)
	return m, nil
}

// CreateSession opens a dashboard session for a user and returns the cookie
// value, once: the row keeps only its SHA-256, so a stolen database is not a
// drawer of live sessions. ip and userAgent are recorded as they arrived at
// sign-in, for the user's own "sign out everywhere" page; neither is
// validated here, since both are display text and never a lookup key.
func (s *Store) CreateSession(ctx context.Context, userID string, ttl time.Duration, ip, userAgent string) (string, error) {
	return s.createSession(ctx, userID, ttl, ip, userAgent, "", false)
}

// CreateSessionWithoutSecondFactor is CreateSession for a password-only
// sign-in: the row is inserted only while the user has no second factor, and
// the user row is locked FOR SHARE for the statement, so a confirmation racing
// it either commits first, and ErrTwoFactorEnabled comes back, or waits and
// then ends the session this one opened.
func (s *Store) CreateSessionWithoutSecondFactor(ctx context.Context, userID string, ttl time.Duration, ip, userAgent string) (string, error) {
	return s.createSession(ctx, userID, ttl, ip, userAgent, "", true)
}

func (s *Store) createSession(ctx context.Context, userID string, ttl time.Duration, ip, userAgent, prefix string,
	passwordOnly bool) (string, error) {
	if ttl <= 0 {
		return "", errors.New("store: session needs a lifetime")
	}
	// 32 bytes rather than the 16 a token gets: a session cookie is presented
	// by a browser on every request and nobody ever has to type it.
	secret, err := randomHex(32)
	if err != nil {
		return "", err
	}
	secret = prefix + secret
	id, err := s.freeID(ctx, `SELECT COUNT(*) FROM sessions WHERE id = $1`)
	if err != nil {
		return "", fmt.Errorf("store: create session: %w", err)
	}
	now := s.now()
	q := `INSERT INTO sessions (id, user_id, token_hash, expires_at, created_at, ip, user_agent)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`
	if passwordOnly {
		q = `INSERT INTO sessions (id, user_id, token_hash, expires_at, created_at, ip, user_agent)
			SELECT $1, u.id, $3, $4, $5, $6, $7 FROM users u WHERE u.id = $2 AND NOT u.totp_enabled FOR SHARE OF u`
	}
	tag, err := s.pool.Exec(ctx, q, id, userID, hashSecret(secret), stored(now.Add(ttl)), now, ip, userAgent)
	if err != nil {
		return "", fmt.Errorf("store: create session: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return "", ErrTwoFactorEnabled
	}
	return secret, nil
}

// SingleSignOnPrefix starts the secret of a session opened through single sign-on. The stored hash covers it, so a
// session cannot be given it or lose it afterwards.
const SingleSignOnPrefix = "sso-"

const singleSignOnTagLength = 16

// SingleSignOnTag names the pin a single sign-on session was opened under: an issuer and a subject.
func SingleSignOnTag(issuer, subject string) string {
	sum := sha256.Sum256([]byte(issuer + "\x00" + subject))
	return hex.EncodeToString(sum[:])[:singleSignOnTagLength]
}

// SingleSignOnSession returns the tag a single sign-on session's secret carries, and false for any other string.
func SingleSignOnSession(secret string) (tag string, ok bool) {
	rest, ok := strings.CutPrefix(secret, SingleSignOnPrefix)
	if !ok {
		return "", false
	}
	tag, random, ok := strings.Cut(rest, "-")
	if !ok || len(tag) != singleSignOnTagLength || random == "" {
		return "", false
	}
	return tag, true
}

// CreateSingleSignOnSession is CreateSession for a sign-in through single sign-on, which no second factor of the
// user's holds back: the secret carries tag, which must be [SingleSignOnTag]'s.
func (s *Store) CreateSingleSignOnSession(ctx context.Context, userID, tag string, ttl time.Duration,
	ip, userAgent string) (string, error) {
	if len(tag) != singleSignOnTagLength {
		return "", errors.New("store: single sign-on session needs its pin's tag")
	}
	return s.createSession(ctx, userID, ttl, ip, userAgent, SingleSignOnPrefix+tag+"-", false)
}

// Session is one dashboard sign-in, as a user's own "sign out everywhere"
// page lists it: where it was opened from and when, never the secret, which
// nothing reads back once CreateSession has returned it.
type Session struct {
	ID        string
	IP        string
	UserAgent string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// SessionsForUser lists every session userID currently holds, newest first.
// A session that has expired but survived to the next retention sweep is left
// out: it can no longer sign anyone in, so it has nothing to tell this page.
func (s *Store) SessionsForUser(ctx context.Context, userID string) ([]Session, error) {
	const q = `SELECT id, ip, user_agent, created_at, expires_at FROM sessions
		WHERE user_id = $1 AND expires_at > $2 ORDER BY created_at DESC`
	rows, err := s.pool.Query(ctx, q, userID, s.now())
	if err != nil {
		return nil, fmt.Errorf("store: sessions for user %q: %w", userID, err)
	}
	defer rows.Close()
	out := make([]Session, 0)
	for rows.Next() {
		var sess Session
		if err := rows.Scan(&sess.ID, &sess.IP, &sess.UserAgent, &sess.CreatedAt, &sess.ExpiresAt); err != nil {
			return nil, fmt.Errorf("store: sessions for user %q: %w", userID, err)
		}
		out = append(out, sess)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: sessions for user %q: %w", userID, err)
	}
	return out, nil
}

// DeleteSessionsForUser ends every session userID holds -- "sign out
// everywhere", the session the request asking for it is using included.
func (s *Store) DeleteSessionsForUser(ctx context.Context, userID string) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, userID); err != nil {
		return fmt.Errorf("store: delete sessions for user %q: %w", userID, err)
	}
	return nil
}

// SessionUser resolves a session cookie to the user who signed in with it. An
// expired session, a deleted one and one that never existed are the same
// ErrNotFound: nothing about which is disclosed to whoever presented it.
func (s *Store) SessionUser(ctx context.Context, secret string) (model.User, error) {
	q := `SELECT ` + columnsOf("u", userColumns) + `, s.expires_at
		FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.token_hash = $1`
	var u model.User
	var expires time.Time
	err := s.pool.QueryRow(ctx, q, hashSecret(secret)).
		Scan(&u.ID, &u.Email, &u.Name, &u.IsAdmin, &u.Active, &u.CreatedAt, &u.TwoFactor, &expires)
	if notFound(err) {
		return model.User{}, fmt.Errorf("store: session: %w", ErrNotFound)
	}
	if err != nil {
		return model.User{}, fmt.Errorf("store: session: %w", err)
	}
	if s.expired(expires) || !u.Active {
		return model.User{}, fmt.Errorf("store: session: %w", ErrNotFound)
	}
	return u, nil
}

// DeleteSession ends one session. A cookie that resolves to nothing is
// already ended, which is why this reports no error for it.
func (s *Store) DeleteSession(ctx context.Context, secret string) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, hashSecret(secret)); err != nil {
		return fmt.Errorf("store: delete session: %w", err)
	}
	return nil
}

// scanUser reads one row of userColumns.
func scanUser(sc scanner) (model.User, error) {
	var u model.User
	if err := sc.Scan(&u.ID, &u.Email, &u.Name, &u.IsAdmin, &u.Active, &u.CreatedAt, &u.TwoFactor); err != nil {
		return model.User{}, err
	}
	return u, nil
}

// columnsOf qualifies a column list with a table alias, so a join can reuse
// the projection its scan function already expects.
func columnsOf(alias, columns string) string {
	parts := strings.Split(columns, ", ")
	for i, p := range parts {
		parts[i] = alias + "." + strings.TrimSpace(p)
	}
	return strings.Join(parts, ", ")
}

// normalEmail is the one form an address is stored and looked up in.
func normalEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}
