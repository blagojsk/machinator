package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// The most pages of open pull requests one poll reads of one repository, and how many a page holds. A listing that
// fills its last page may be cut, and a cut listing removes nothing.
const (
	pollPageSize = 100
	pollMaxPages = 3
)

// pullRequest is what the hub reads of a pull request, from a listing, from one read or from a webhook: the number,
// whether it is open, and where its head and its base are. Its title and its body are never decoded.
type pullRequest struct {
	Number         int
	Open           bool
	HeadBranch     string
	HeadCommit     string
	HeadRepository string // "" when the head repository is gone, which is a fork that was deleted
	BaseBranch     string
	BaseRepository string
}

// githubPull is the part of GitHub's pull request object this hub reads. A null head repository decodes to nil.
type githubPull struct {
	Number int    `json:"number"`
	State  string `json:"state"`
	Head   struct {
		Ref  string      `json:"ref"`
		SHA  string      `json:"sha"`
		Repo *githubRepo `json:"repo"`
	} `json:"head"`
	Base struct {
		Ref  string      `json:"ref"`
		Repo *githubRepo `json:"repo"`
	} `json:"base"`
}

// githubRepo is the repository object's one field.
type githubRepo struct {
	FullName string `json:"full_name"`
}

func (g githubPull) pullRequest() pullRequest {
	pr := pullRequest{
		Number:     g.Number,
		Open:       g.State == "open",
		HeadBranch: g.Head.Ref,
		HeadCommit: g.Head.SHA,
		BaseBranch: g.Base.Ref,
	}
	if g.Head.Repo != nil {
		pr.HeadRepository = g.Head.Repo.FullName
	}
	if g.Base.Repo != nil {
		pr.BaseRepository = g.Base.Repo.FullName
	}
	return pr
}

// repositoryPattern is what a repository name is checked against before it reaches a URL: the source url is an
// operator's string and the name is never trusted for being one GitHub accepted.
var repositoryPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}/[A-Za-z0-9._-]{1,100}$`)

// maxPullBody bounds what is read of one answer of GitHub.
const maxPullBody = 16 << 20

// getGitHub reads one path of the GitHub API with an installation token and decodes the JSON answer into out. A
// refusal is its status and nothing of the body, which GitHub wrote and the hub does not copy into its own records.
func (s *Service) getGitHub(ctx context.Context, token, path string, out any) (int, error) {
	url := strings.TrimSuffix(s.githubAPIBase, "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, fmt.Errorf("%w: build request", ErrGitHubApp)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	res, err := s.httpClient().Do(req)
	if err != nil {
		return 0, fmt.Errorf("%w: the request failed: %w", ErrGitHubApp, err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return res.StatusCode, githubAnswered(res.StatusCode,
			fmt.Errorf("%w: github answered %s", ErrGitHubApp, res.Status))
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxPullBody)).Decode(out); err != nil {
		return res.StatusCode, fmt.Errorf("%w: the answer is not what the API documents: %w",
			ErrGitHubApp, undecoded{err})
	}
	return res.StatusCode, nil
}

// listOpenPullRequests reads the open pull requests of a repository, at most three pages. complete is false when
// the last page read was full, so the listing may be cut.
func (s *Service) listOpenPullRequests(ctx context.Context, token, repository string) ([]pullRequest, bool, error) {
	if !repositoryPattern.MatchString(repository) {
		return nil, false, model.Refused(fmt.Errorf("%w: the repository name is not usable", ErrGitHubApp))
	}
	var out []pullRequest
	for page := 1; page <= pollMaxPages; page++ {
		var got []githubPull
		path := fmt.Sprintf("/repos/%s/pulls?state=open&per_page=%d&page=%d", repository, pollPageSize, page)
		if _, err := s.getGitHub(ctx, token, path, &got); err != nil {
			return nil, false, err
		}
		for _, g := range got {
			out = append(out, g.pullRequest())
		}
		if len(got) < pollPageSize {
			return out, true, nil
		}
	}
	return out, false, nil
}

// readPullRequestWith reads one pull request. gone is true for one GitHub says is not there, which is how a deleted
// repository or a transferred pull request ends.
func (s *Service) readPullRequestWith(ctx context.Context, token, repository string,
	number int) (pr pullRequest, gone bool, err error) {
	if !repositoryPattern.MatchString(repository) || number < 1 {
		return pullRequest{}, false, model.Refused(fmt.Errorf("%w: the repository name is not usable", ErrGitHubApp))
	}
	var got githubPull
	status, err := s.getGitHub(ctx, token, fmt.Sprintf("/repos/%s/pulls/%d", repository, number), &got)
	if status == http.StatusNotFound {
		return pullRequest{}, true, nil
	}
	if err != nil {
		return pullRequest{}, false, err
	}
	return got.pullRequest(), false, nil
}

// sourceToken mints the installation token of a GitHub App git source. It is a local value of the caller and is
// stored nowhere.
func (s *Service) sourceToken(ctx context.Context, org *store.OrgStore, sourceID string) (string, error) {
	src, err := org.GitSourceByID(ctx, sourceID)
	if err != nil {
		return "", err
	}
	if src.Kind != model.GitHubAppSource {
		return "", ErrPreviewSource
	}
	config, err := org.GitSourceConfig(ctx, sourceID)
	if err != nil {
		return "", err
	}
	return s.installationToken(ctx, config.AppID, config.InstallationID, config.AppPrivateKey)
}

// readPullRequest reads one pull request of a base application's repository with a token minted for the one read.
func (s *Service) readPullRequest(ctx context.Context, org *store.OrgStore, sourceID, repository string,
	number int) (pullRequest, error) {
	token, err := s.sourceToken(ctx, org, sourceID)
	if err != nil {
		return pullRequest{}, err
	}
	pr, gone, err := s.readPullRequestWith(ctx, token, repository, number)
	if err != nil {
		return pullRequest{}, err
	}
	if gone {
		return pullRequest{}, fmt.Errorf("pull request %d: %w", number, store.ErrNotFound)
	}
	return pr, nil
}

// startPreviewPoll starts one poll of GitHub unless the previous one is still running.
func (s *Service) startPreviewPoll(ctx context.Context) {
	select {
	case <-s.previewPolling:
	default:
		return
	}
	s.background(func() {
		defer func() { s.previewPolling <- struct{}{} }()
		s.pollPreviews(ctx)
	})
}

// pollGroup is what one poll of one repository covers: the base applications whose settings it writes the result
// to, under the git source they are cloned with.
type pollGroup struct {
	sourceID   string
	repository string
	bases      []model.Application
}

// pollPreviews is one poll: for every GitHub App source an application with previews on names, and every repository
// those applications name, the open pull requests are listed and reconciled, and a preview whose pull request has
// gone from the listing is removed only after a read of that pull request says it is closed.
func (s *Service) pollPreviews(ctx context.Context) {
	all, err := s.st.Across().PolledPreviewSettingsAcrossOrganizations(ctx)
	if err != nil {
		s.log.Error("hub: list preview settings", "error", err)
		return
	}
	byOrg := make(map[string][]string)
	for _, set := range all {
		byOrg[set.OrgID] = append(byOrg[set.OrgID], set.ApplicationID)
	}
	orgs := make([]string, 0, len(byOrg))
	for id := range byOrg {
		orgs = append(orgs, id)
	}
	sort.Strings(orgs)
	for _, orgID := range orgs {
		if err := s.requireOpenOrganization(ctx, orgID); err != nil {
			continue
		}
		s.pollOrganization(ctx, s.st.Org(orgID), byOrg[orgID])
	}
}

// pollOrganization polls the repositories of one organization's preview-enabled applications.
func (s *Service) pollOrganization(ctx context.Context, org *store.OrgStore, applicationIDs []string) {
	groups := make(map[string]*pollGroup)
	for _, id := range applicationIDs {
		app, err := org.ApplicationByID(ctx, id)
		if err != nil || app.PreviewOf != "" || app.SourceID == "" {
			continue
		}
		repository, ok := githubRepositoryOf(app)
		if !ok {
			continue
		}
		key := app.SourceID + " " + repository
		if groups[key] == nil {
			groups[key] = &pollGroup{sourceID: app.SourceID, repository: repository}
		}
		groups[key].bases = append(groups[key].bases, app)
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	type minted struct {
		token string
		err   error
	}
	tokens := make(map[string]minted)
	for _, key := range keys {
		g := groups[key]
		m, ok := tokens[g.sourceID]
		if !ok {
			m.token, m.err = s.sourceToken(ctx, org, g.sourceID)
			tokens[g.sourceID] = m
		}
		if m.err != nil {
			s.recordPoll(ctx, org, g.bases, m.err)
			continue
		}
		s.recordPoll(ctx, org, g.bases, s.pollRepository(ctx, org, m.token, g))
	}
}

// recordPoll writes the outcome of one repository's poll on the settings it covered, where a member reads it. Only a
// refusal or an outage keeps its own text; the cause of any other failure goes to the log.
func (s *Service) recordPoll(ctx context.Context, org *store.OrgStore, bases []model.Application, pollErr error) {
	text := s.pollErrorText(pollErr)
	for _, base := range bases {
		if err := org.SetPreviewPoll(ctx, base.ID, s.now(), text); err != nil {
			s.log.Error("hub: record a preview poll", "application", base.ID, "error", err)
		}
	}
}

func (s *Service) pollErrorText(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, store.ErrNotFound):
		return "the git source cannot be read"
	case IsRefusal(err), IsProviderOutage(err), IsPreviewInvalid(err):
		return err.Error()
	}
	s.log.Error("hub: poll previews", "error", err)
	if errors.Is(err, ErrGitHubApp) {
		return "github app: github could not be reached or its answer could not be read"
	}
	return "the poll failed; the hub's log has the cause"
}

// pollRepository lists one repository and reconciles what it finds. It returns the error that is written to the
// covered settings' poll_error.
func (s *Service) pollRepository(ctx context.Context, org *store.OrgStore, token string, g *pollGroup) error {
	open, complete, err := s.listOpenPullRequests(ctx, token, g.repository)
	if err != nil {
		return err
	}
	listed := make(map[int]bool, len(open))
	for _, pr := range open {
		listed[pr.Number] = true
		if _, err := s.reconcilePullRequest(ctx, org, g.sourceID, g.repository, pr, PreviewActor); err != nil {
			s.log.Error("hub: reconcile a pull request", "repository", g.repository, "number", pr.Number, "error", err)
		}
	}
	if !complete {
		return nil
	}
	return s.closeUnlisted(ctx, org, token, g, listed)
}

// closeUnlisted checks the pull requests the listing no longer holds. Only a row whose repository is the one that was
// listed is compared, and only a single read that says closed or 404 closes it: absence from a listing is never
// enough.
func (s *Service) closeUnlisted(ctx context.Context, org *store.OrgStore, token string, g *pollGroup,
	listed map[int]bool) error {
	var firstErr error
	checked := make(map[int]bool)
	for _, base := range g.bases {
		rows, err := org.Previews(ctx, store.PreviewFilter{BaseApplicationID: base.ID})
		if err != nil {
			return err
		}
		for _, pv := range rows {
			if pv.Kind != model.PreviewPullRequest || pv.Repository != g.repository ||
				listed[pv.Number] || checked[pv.Number] {
				continue
			}
			checked[pv.Number] = true
			pr, gone, err := s.readPullRequestWith(ctx, token, g.repository, pv.Number)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			if gone || !pr.Open {
				if err := s.closePullRequest(ctx, org, g.repository, pv.Number, PreviewActor); err != nil {
					return err
				}
			}
		}
	}
	return firstErr
}
