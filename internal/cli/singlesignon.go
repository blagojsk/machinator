package cli

import (
	"flag"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strings"

	"github.com/blagojsk/machinator/v2/internal/hub"
)

const (
	oidcIssuerEnv     = "MACHINATOR_HUB_OIDC_ISSUER"
	oidcClientIDEnv   = "MACHINATOR_HUB_OIDC_CLIENT_ID"
	oidcSecretEnv     = "MACHINATOR_HUB_OIDC_CLIENT_SECRET"
	oidcSecretFileEnv = "MACHINATOR_HUB_OIDC_CLIENT_SECRET_FILE"
	oidcSubjectsEnv   = "MACHINATOR_HUB_OIDC_SUBJECTS"
)

// singleSignOnArgs is what the hub was given about its issuer.
type singleSignOnArgs struct {
	issuer, clientID, secretFile, subjects *string
}

// singleSignOnFlags registers the single sign-on flags. The client secret has a variable and no flag, so that it is
// on no command line.
func singleSignOnFlags(fs *flag.FlagSet) singleSignOnArgs {
	return singleSignOnArgs{
		issuer: fs.String("oidc-issuer", envOr(oidcIssuerEnv, ""),
			"OpenID Connect issuer people may sign in through; empty leaves single sign-on off ("+oidcIssuerEnv+")"),
		clientID: fs.String("oidc-client-id", envOr(oidcClientIDEnv, ""),
			"client id registered at the issuer ("+oidcClientIDEnv+")"),
		secretFile: fs.String("oidc-client-secret-file", envOr(oidcSecretFileEnv, ""),
			"file holding the client secret ("+oidcSecretFileEnv+"), in place of "+oidcSecretEnv),
		subjects: fs.String("oidc-subjects", envOr(oidcSubjectsEnv, ""),
			"comma-separated email=subject pairs: who may sign in through the issuer ("+oidcSubjectsEnv+")"),
	}
}

// resolve checks the settings and returns them for the service, or nil when none is set.
func (a singleSignOnArgs) resolve(publicURL string, hosted bool) (*hub.SingleSignOn, error) {
	issuer, clientID, secretFile, subjects := *a.issuer, *a.clientID, *a.secretFile, *a.subjects
	secret := envOr(oidcSecretEnv, "")
	if issuer == "" && clientID == "" && secret == "" && secretFile == "" && subjects == "" {
		return nil, nil
	}
	switch {
	case issuer == "":
		return nil, hubRefusal("%s is unset and other single sign-on settings are not", oidcIssuerEnv)
	case clientID == "":
		return nil, hubRefusal("%s is unset and %s is set", oidcClientIDEnv, oidcIssuerEnv)
	case secret != "" && secretFile != "":
		return nil, hubRefusal("both %s and %s are set; set one", oidcSecretEnv, oidcSecretFileEnv)
	case secret == "" && secretFile == "":
		return nil, hubRefusal("%s and %s are unset; set one", oidcSecretFileEnv, oidcSecretEnv)
	}
	// The value is not repeated: a URL can carry a password.
	if !validIssuer(issuer) {
		return nil, hubRefusal("%s must be an https URL (http only for a loopback host) with no user, query or fragment",
			oidcIssuerEnv)
	}
	if publicURL == "" {
		return nil, hubRefusal("%s needs MACHINATOR_HUB_PUBLIC_URL: the redirect URI is built from it", oidcIssuerEnv)
	}
	// Only here: the example files' placeholder would otherwise reach the issuer as a redirect URI it refuses.
	if !validPublicURL(publicURL) {
		return nil, hubRefusal("MACHINATOR_HUB_PUBLIC_URL must be an http or https URL with no user, query or fragment "+
			"when %s is set", oidcIssuerEnv)
	}
	if hosted {
		return nil, hubRefusal("%s cannot be set with --hosted", oidcIssuerEnv)
	}
	if secretFile != "" {
		data, err := os.ReadFile(secretFile)
		if err != nil {
			return nil, hubRefusal("%s: %w", oidcSecretFileEnv, err)
		}
		if secret = strings.TrimSpace(string(data)); secret == "" {
			return nil, hubRefusal("%s: %s is empty", oidcSecretFileEnv, secretFile)
		}
	}
	pins, err := parseSubjects(subjects)
	if err != nil {
		return nil, err
	}
	return &hub.SingleSignOn{Issuer: issuer, ClientID: clientID, ClientSecret: secret, Subjects: pins}, nil
}

func validPublicURL(raw string) bool {
	u, ok := plainURL(raw)
	return ok && (u.Scheme == "https" || u.Scheme == "http")
}

// plainURL parses an absolute URL that has no user, query or fragment.
func plainURL(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	return u, err == nil && u.Host != "" && u.User == nil && !strings.ContainsAny(raw, "?#")
}

func validIssuer(raw string) bool {
	u, ok := plainURL(raw)
	if !ok {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return u.Scheme == "https" || (u.Scheme == "http" && (u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())))
}

// parseSubjects reads comma-separated email=subject pairs into the email each subject signs in as. A refusal names
// the entry by its place and not by its text.
func parseSubjects(list string) (map[string]string, error) {
	pins, emails := map[string]string{}, map[string]bool{}
	if list == "" {
		return pins, nil
	}
	for i, entry := range strings.Split(list, ",") {
		email, subject, ok := strings.Cut(entry, "=")
		email, subject = strings.ToLower(strings.TrimSpace(email)), strings.TrimSpace(subject)
		if !ok || email == "" || subject == "" {
			return nil, hubRefusal("%s: entry %d is not email=subject", oidcSubjectsEnv, i+1)
		}
		if _, repeated := pins[subject]; repeated || emails[email] {
			return nil, hubRefusal("%s: entry %d repeats an email or a subject", oidcSubjectsEnv, i+1)
		}
		pins[subject], emails[email] = email, true
	}
	return pins, nil
}

// logSingleSignOn is the hub's one start-up line about its issuer.
func logSingleSignOn(logger *slog.Logger, sso *hub.SingleSignOn, publicURL string, requireTwoFactor bool) {
	if sso == nil {
		return
	}
	attrs := []any{"issuer", sso.Issuer, "redirect_uri",
		strings.TrimRight(publicURL, "/") + hub.SingleSignOnCallbackPath, "pinned", len(sso.Subjects)}
	if requireTwoFactor {
		attrs = append(attrs, "second_factor", "the issuer's sign-in stands in for this hub's for them")
	}
	logger.Info("hub: single sign-on", attrs...)
	if len(sso.Subjects) == 0 {
		logger.Warn("hub: no subject is pinned, so every single sign-on is refused with its subject shown")
	}
}
