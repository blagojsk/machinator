package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// Git sources are the credentials the hub holds for a repository, and the
// push webhooks that deploy from them. Two kinds, one record: a deploy key
// the hub generated, whose private half travels to a host with the deploy,
// and a GitHub App, for which the hub mints an installation token per deploy
// and puts it in a clone url nothing writes down.
//
// Everything here goes through [Service] like every other write: an `act`
// scope is checked at the door that called it, and every write leaves an
// action event naming the actor.

// The errors a caller distinguishes.
var (
	// ErrGitSourceInUse is returned when a git source an application still
	// clones with is asked to be removed.
	ErrGitSourceInUse = errors.New("the git source is still in use")
	// ErrGitSourceKind is returned when a git source of one kind is asked
	// for something only the other can do.
	ErrGitSourceKind = errors.New("wrong git source kind")
)

// ListGitSources returns the organization's git sources. The private half of
// each is not on the record at all, so a listing cannot leak one.
func (s *Service) ListGitSources(ctx context.Context, p model.Principal) ([]model.GitSource, error) {
	return s.org(p).ListGitSources(ctx)
}

// ResolveGitSource finds a git source by id or, failing that, by name --
// the one place either is turned into a source, for the same reason
// ResolveHost is.
func (s *Service) ResolveGitSource(ctx context.Context, p model.Principal, idOrName string) (model.GitSource, error) {
	src, err := s.org(p).GitSourceByID(ctx, idOrName)
	if err == nil {
		return src, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return model.GitSource{}, err
	}
	src, err = s.org(p).GitSourceByName(ctx, idOrName)
	if err != nil {
		return model.GitSource{}, fmt.Errorf("git source %q: %w", idOrName, err)
	}
	return src, nil
}

// CreateDeployKeySource generates an ed25519 keypair, seals the private half
// and returns the source together with the public line -- the one an operator
// pastes into the repository's deploy keys. The line is on the record too, so
// `source show` can print it again; the private half never leaves the store
// except into a deploy's own command.
func (s *Service) CreateDeployKeySource(ctx context.Context, p model.Principal, name string) (model.GitSource, error) {
	if err := requireEveryProject(p); err != nil {
		return model.GitSource{}, err
	}
	key, err := newDeployKey("machinator " + name)
	if err != nil {
		return model.GitSource{}, err
	}
	src, err := s.org(p).AddGitSource(ctx, model.DeployKeySource, name,
		model.GitSourceConfig{PrivateKey: key.private}, key.public)
	if err != nil {
		return model.GitSource{}, err
	}
	s.action(ctx, p, src.Name, fmt.Sprintf("deploy key source %s added by %s", src.Name, p.Actor()))
	return src, nil
}

// CreateGitHubAppSource stores a GitHub App installation: the app id, the
// installation id, the app's private key and the secret its push webhooks are
// signed with. The key is checked before it is stored -- a key that will not
// parse is a mistake to hear about now rather than at the first deploy.
func (s *Service) CreateGitHubAppSource(ctx context.Context, p model.Principal,
	name, appID, installationID, privateKeyPEM, webhookSecret string) (model.GitSource, error) {
	if err := requireEveryProject(p); err != nil {
		return model.GitSource{}, err
	}
	if !model.ValidGitHubID(appID) {
		return model.GitSource{}, fmt.Errorf("app id %q is not a number: %w", appID, ErrGitSourceKind)
	}
	if !model.ValidGitHubID(installationID) {
		return model.GitSource{}, fmt.Errorf("installation id %q is not a number: %w", installationID, ErrGitSourceKind)
	}
	if _, err := parseRSAPrivateKey(privateKeyPEM); err != nil {
		return model.GitSource{}, err
	}
	if webhookSecret == "" {
		return model.GitSource{}, fmt.Errorf("a webhook secret is required: %w", ErrGitSourceKind)
	}
	src, err := s.org(p).AddGitSource(ctx, model.GitHubAppSource, name, model.GitSourceConfig{
		AppID:          appID,
		InstallationID: installationID,
		AppPrivateKey:  privateKeyPEM,
		WebhookSecret:  webhookSecret,
	}, "")
	if err != nil {
		return model.GitSource{}, err
	}
	s.action(ctx, p, src.Name, fmt.Sprintf("github app source %s added by %s", src.Name, p.Actor()))
	return src, nil
}

// DeleteGitSource removes a git source, refusing while an application still
// clones with it.
func (s *Service) DeleteGitSource(ctx context.Context, p model.Principal, id string) error {
	if err := requireEveryProject(p); err != nil {
		return err
	}
	src, err := s.org(p).GitSourceByID(ctx, id)
	if err != nil {
		return err
	}
	apps, err := s.org(p).ListApplications(ctx, store.ApplicationFilter{SourceID: id})
	if err != nil {
		return err
	}
	if len(apps) > 0 {
		return fmt.Errorf("%s is used by %d application(s): %w", src.Name, len(apps), ErrGitSourceInUse)
	}
	if err := s.org(p).DeleteGitSource(ctx, id); err != nil {
		return err
	}
	s.action(ctx, p, src.Name, fmt.Sprintf("git source %s removed by %s", src.Name, p.Actor()))
	return nil
}

// deployCredential is what one deploy needs to reach a private repository:
// the key it clones with, or the url that carries a token. Both are empty for
// an application that names no source, which is every public repository and
// every one whose key is already on its hosts.
type deployCredential struct {
	deployKey string
	cloneURL  string
}

// gitCredential resolves an application's git source into the credential its
// deploy carries. A GitHub App's installation token is minted here, per
// deploy: it lasts an hour, so there is nothing worth storing and nothing to
// expire.
//
// kind is what this one command does rather than what the application is: a
// built application deployed from a build host runs an image on its target
// hosts, and a clone credential minted for a command that clones nothing is
// a secret sent for no reason.
func (s *Service) gitCredential(ctx context.Context, org *store.OrgStore, app model.Application,
	kind model.ApplicationKind, source model.DeploySource) (deployCredential, error) {
	// Only a kind that clones needs one. An image application naming a source
	// is a mistake somebody can make, and refusing its deploy over a
	// credential nothing would use is the wrong answer to it.
	if app.SourceID == "" || !kind.Clones() {
		return deployCredential{}, nil
	}
	src, err := org.GitSourceByID(ctx, app.SourceID)
	if err != nil {
		return deployCredential{}, err
	}
	config, err := org.GitSourceConfig(ctx, app.SourceID)
	if err != nil {
		return deployCredential{}, err
	}
	switch src.Kind {
	case model.DeployKeySource:
		return deployCredential{deployKey: config.PrivateKey}, nil
	case model.GitHubAppSource:
		repository, ok := model.GitHubRepository(source.URL)
		if !ok {
			return deployCredential{}, fmt.Errorf("source url %q names no GitHub repository: %w",
				source.URL, ErrGitSourceKind)
		}
		token, err := s.installationToken(ctx, config.AppID, config.InstallationID, config.AppPrivateKey)
		if err != nil {
			return deployCredential{}, err
		}
		return deployCredential{cloneURL: model.GitHubCloneURL(repository, token)}, nil
	}
	return deployCredential{}, fmt.Errorf("%q: %w", src.Kind, ErrGitSourceKind)
}

// pushCommitLimit is the most commits GitHub ever puts in a push payload's
// "commits" array -- its own documented cap. A push carrying this many has
// been truncated -- the payload says so nowhere -- so the changed files it
// lists are not the whole set and no application may be skipped on the
// strength of them.
const pushCommitLimit = 2048

// pushEvent is the part of GitHub's push payload this hub reads. Every other
// key it sends is left alone, which is what keeps a change to the rest of the
// payload from breaking this.
type pushEvent struct {
	Ref        string `json:"ref"`
	After      string `json:"after"`
	Deleted    bool   `json:"deleted"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
	Commits []struct {
		Added    []string `json:"added"`
		Removed  []string `json:"removed"`
		Modified []string `json:"modified"`
	} `json:"commits"`
}

// files is every path the push touched, and whether the list can be trusted.
// A push with no commits in it, or with as many as GitHub will ever send,
// tells nothing reliable about what changed.
func (e pushEvent) files() ([]string, bool) {
	if len(e.Commits) == 0 || len(e.Commits) >= pushCommitLimit {
		return nil, false
	}
	var files []string
	for _, c := range e.Commits {
		files = append(files, c.Added...)
		files = append(files, c.Removed...)
		files = append(files, c.Modified...)
	}
	return files, len(files) > 0
}

// GitHubHookDeploy verifies a push webhook's signature against the git
// source's own secret and deploys every application on that source whose
// repository and ref the push names and whose watched paths it touched.
//
// Every refusal is [store.ErrNotFound] -- a source id nobody holds, a missing
// signature, a wrong one -- so the endpoint answers 404 to all of them and a
// caller cannot use it to find out which sources a hub holds. A push that
// matches no application is not a refusal: it answers with no deployments,
// because a monorepo pushing a directory this hub does not deploy is the
// ordinary case and not an error.
func (s *Service) GitHubHookDeploy(ctx context.Context, sourceID, event, signature string,
	body []byte) ([]model.Deployment, error) {
	if err := refuseAct(); err != nil {
		return nil, err
	}
	src, err := s.st.Across().GitSourceAcrossOrganizations(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	org := s.st.Org(src.OrgID)
	config, err := org.GitSourceConfig(ctx, src.ID)
	if err != nil {
		return nil, err
	}
	if config.WebhookSecret == "" || !validSignature(config.WebhookSecret, signature, body) {
		return nil, fmt.Errorf("hook %q: %w", sourceID, store.ErrNotFound)
	}
	// AuthenticateHost and AuthenticateToken both gate on this once the
	// credential has checked out; a hook authenticates by its own signature
	// rather than through either, so it has to ask here instead of getting
	// the gate for free the way every other door does.
	if err := s.requireOpenOrganization(ctx, src.OrgID); err != nil {
		return nil, err
	}
	// Read only after the signature: an unverified body is never looked at for its event. Anything but a push or a
	// pull request is acknowledged and ignored, and a delivery with no event header is a push, as it always was.
	switch event {
	case "", "push":
	case "pull_request":
		return s.pullRequestHook(ctx, org, src.ID, src.OrgID, body)
	default:
		return []model.Deployment{}, nil
	}
	var push pushEvent
	if err := json.Unmarshal(body, &push); err != nil {
		return nil, fmt.Errorf("push payload: %w", err)
	}
	// A deleted branch is a push with no commit to deploy; deploying the
	// zero sha would fail on the host with nothing useful in the log.
	if push.Deleted || push.Ref == "" {
		return []model.Deployment{}, nil
	}
	principal := model.Principal{OrgID: src.OrgID, Reach: model.ReachAll()}
	apps, err := org.ListApplications(ctx, store.ApplicationFilter{SourceID: src.ID})
	if err != nil {
		return nil, err
	}
	files, trusted := push.files()

	// Matched before anything is queued: a push naming several applications
	// must not deploy the first few and then fail on one with no hosts,
	// which a redelivery would only queue those first few again. Every
	// field this checks is already in apps, so the pass costs nothing a
	// second call would not have paid anyway.
	var matched []model.Application
	for _, app := range apps {
		// A preview's source ref is its head branch, so a push would match it and every commit would deploy twice,
		// once for the push and once for the pull request's synchronize.
		if app.PreviewOf != "" || !pushMatches(app, push) {
			continue
		}
		if trusted && !app.Touches(files) {
			continue
		}
		if len(app.Hosts) == 0 {
			return nil, fmt.Errorf("%s: %w", app.Name, ErrNoHosts)
		}
		matched = append(matched, app)
	}

	queued := make([]model.Deployment, 0)
	for _, app := range matched {
		rows, err := s.Deploy(ctx, principal, app, pushRef(push), HookActor)
		if err != nil {
			return nil, err
		}
		queued = append(queued, rows...)
	}
	return queued, nil
}

// pushMatches reports whether one application is what this push is about: the
// same repository, and the ref it deploys from.
func pushMatches(app model.Application, push pushEvent) bool {
	source := model.DeploySourceOf(app.Source)
	repository, ok := model.GitHubRepository(source.URL)
	if !ok || repository != push.Repository.FullName {
		return false
	}
	// GitHub sends the fully qualified ref; an application names the short
	// one, so both spellings of the same branch or tag are compared.
	return push.Ref == source.Ref ||
		push.Ref == "refs/heads/"+source.Ref ||
		push.Ref == "refs/tags/"+source.Ref
}

// zeroSHA is what a forge puts in a push's "after" when the ref was deleted:
// forty zeros, which is hex and would otherwise pass for a commit.
const zeroSHA = "0000000000000000000000000000000000000000"

// pushRef is the commit a push deploys. The sha rather than the branch,
// because the branch may have moved again between the push and the clone and
// a deploy should be of what was pushed. A payload without a usable one falls
// back to the application's own ref.
func pushRef(push pushEvent) string {
	if push.After != zeroSHA && model.ValidCommit(push.After) {
		return push.After
	}
	return ""
}

// pullRequestEvent is the part of GitHub's pull_request payload this hub reads.
type pullRequestEvent struct {
	PullRequest githubPull `json:"pull_request"`
	Repository  githubRepo `json:"repository"`
}

// pullRequestHook reconciles a pull request a verified webhook reported. The repository is the event's own, the
// state is the pull request's, and the action is not read: every action means "look at this pull request now".
func (s *Service) pullRequestHook(ctx context.Context, org *store.OrgStore, sourceID, orgID string,
	body []byte) ([]model.Deployment, error) {
	var ev pullRequestEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		return nil, fmt.Errorf("pull request payload: %w", err)
	}
	pr := ev.PullRequest.pullRequest()
	if pr.Number < 1 || ev.Repository.FullName == "" {
		return []model.Deployment{}, nil
	}
	rows, err := s.reconcilePullRequest(ctx, org, sourceID, ev.Repository.FullName, pr, HookActor)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []model.Deployment{}
	}
	return rows, nil
}
