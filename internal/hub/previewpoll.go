package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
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
