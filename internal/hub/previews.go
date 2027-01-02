package hub

import (
	"context"
	"errors"
	"fmt"
	"maps"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// PreviewActor is the actor of what the poll and the removal sweep do: they act for nobody.
const PreviewActor = "preview"

// previewNotQueued is what a preview's last_error says when the deploy it is owed could not be queued.
const previewNotQueued = store.PreviewNotQueued

// The refusals of previews, each with the sentence and the status design.md gives it. The API maps them in one
// place.
var (
	// ErrPreviewKind is the refusal of previews for an application that is not cloned.
	ErrPreviewKind = errors.New("previews need an application that is cloned")
	// ErrPreviewHost is the refusal of a preview host that cannot give an instant address.
	ErrPreviewHost = errors.New("the preview host needs a wildcard domain and its proxy on")
	// ErrPreviewHostTunnel is the refusal of a preview host that is reached through a tunnel or a relay.
	ErrPreviewHostTunnel = errors.New("the preview host is reached through a tunnel")
	// ErrPreviewAddress is what a preview's last_error says when its address belongs to another application.
	ErrPreviewAddress = errors.New("the address is already used on the preview host")
	// ErrHostHasPreviews is the refusal of a tunnel or a relay on a host previews are tied to.
	ErrHostHasPreviews = errors.New("the host is a preview host")
	// ErrPreviewSource is the refusal of a pull request preview for a source that is not a GitHub App.
	ErrPreviewSource = errors.New("a pull request preview needs a GitHub App git source")
	// ErrPreviewFork is the refusal of a pull request whose head is in another repository.
	ErrPreviewFork = errors.New("the pull request's head is in another repository")
	// ErrPreviewName is the refusal of a preview whose name cannot be used.
	ErrPreviewName = errors.New("the preview's name is not usable")
	// ErrPreviewsDisabled is the refusal of a preview of an application that has them off.
	ErrPreviewsDisabled = errors.New("previews are not enabled for the application")
	// ErrPreviewLimit is the refusal of a preview over the application's maximum.
	ErrPreviewLimit = store.ErrPreviewLimit
	// ErrHasPreviews is the refusal of a delete or a rename above a live preview.
	ErrHasPreviews = store.ErrHasPreviews
	// ErrIsPreview is the refusal of a change made to a preview's application directly.
	ErrIsPreview = store.ErrIsPreview
	// ErrPreviewFilter is the refusal of a listing that names an application without its place.
	ErrPreviewFilter = errors.New("an application needs its project and environment, and an environment its project")
	// ErrPreviewRequest is the refusal of a request that names both a pull request and a branch, or neither.
	ErrPreviewRequest = errors.New("name either a pull request or a branch with a label")
	// ErrPreviewClosed is the refusal of a preview of a pull request that is not open.
	ErrPreviewClosed = errors.New("the pull request is not open")
	// ErrPreviewBase is the refusal of a pull request aimed at another branch than the application deploys.
	ErrPreviewBase = errors.New("the pull request does not target the branch the application deploys")
	// ErrPreviewLabelTaken is the refusal of a branch preview whose label a preview of another branch holds.
	ErrPreviewLabelTaken = errors.New("the label is taken by a preview of another branch")
	// ErrPreviewDeploy is the answer to a manual request whose deploy could not be queued.
	ErrPreviewDeploy = errors.New("the preview's deploy could not be queued; try again")
	// ErrPreviewRef is the refusal of a branch or a commit that a deploy would not accept.
	ErrPreviewRef = errors.New("the branch or commit is not usable")
)

// IsPreviewConflict reports whether err is a refusal that answers 409: the request is well formed and the state of
// previews, their limit or their host says no.
func IsPreviewConflict(err error) bool {
	for _, target := range []error{ErrHostHasPreviews, ErrPreviewsDisabled, ErrPreviewLimit, ErrHasPreviews, ErrIsPreview,
		ErrPreviewLabelTaken} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

// IsPreviewInvalid reports whether err is a refusal that answers 400: what was asked cannot be made into a preview.
func IsPreviewInvalid(err error) bool {
	for _, target := range []error{
		ErrPreviewKind, ErrPreviewHost, ErrPreviewHostTunnel, ErrPreviewSource, ErrPreviewFork, ErrPreviewName,
		ErrPreviewFilter, ErrPreviewRequest, ErrPreviewClosed, ErrPreviewBase, ErrPreviewRef, model.ErrInvalidPreview,
	} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

// PreviewRequest is what a manual request names: a base application and either a pull request or a branch with
// the label its name is made from.
type PreviewRequest struct {
	ApplicationID string
	PullRequest   int
	Branch        string
	Label         string
}

// PreviewSettingsUpdate is a change to an application's preview settings; a nil field is left as it was.
type PreviewSettingsUpdate struct {
	Enabled    *bool
	Host       *string // a host id or name
	MaxCount   *int
	MaxAgeDays *int
	CPUs       *float64
	Memory     *uint64
}

// PreviewSettings returns an application's preview settings, the defaults with previews off when it has none.
func (s *Service) PreviewSettings(ctx context.Context, p model.Principal, applicationID string) (model.PreviewSettings, error) {
	app, err := s.org(p).ApplicationByID(ctx, applicationID)
	if err != nil {
		return model.PreviewSettings{}, err
	}
	if err := reaches(p, app.ProjectID); err != nil {
		return model.PreviewSettings{}, err
	}
	return s.org(p).PreviewSettings(ctx, applicationID)
}

// AllPreviewSettings returns the settings of every application the principal reaches that has any, in one read; an
// application with none reads as the defaults and is not in the list.
func (s *Service) AllPreviewSettings(ctx context.Context, p model.Principal) (map[string]model.PreviewSettings, error) {
	org := s.org(p)
	rows, err := org.AllPreviewSettings(ctx)
	if err != nil {
		return nil, err
	}
	apps, err := org.ListApplications(ctx, store.ApplicationFilter{})
	if err != nil {
		return nil, err
	}
	reached := make(map[string]bool, len(apps))
	for _, a := range apps {
		reached[a.ID] = reaches(p, a.ProjectID) == nil
	}
	out := make(map[string]model.PreviewSettings, len(rows))
	for _, r := range rows {
		if reached[r.ApplicationID] {
			out[r.ApplicationID] = r
		}
	}
	return out, nil
}

// SetPreviewSettings writes an application's preview settings. It takes an owner or an admin that reaches every
// project: turning previews on gives whoever can push a branch code execution on the named host.
func (s *Service) SetPreviewSettings(ctx context.Context, p model.Principal, applicationID string,
	in PreviewSettingsUpdate) (model.PreviewSettings, error) {
	org := s.org(p)
	app, err := org.ApplicationByID(ctx, applicationID)
	if err != nil {
		return model.PreviewSettings{}, err
	}
	if err := reaches(p, app.ProjectID); err != nil {
		return model.PreviewSettings{}, err
	}
	if err := requireOwnerOrAdmin(p); err != nil {
		return model.PreviewSettings{}, err
	}
	if err := refuseAct(); err != nil {
		return model.PreviewSettings{}, err
	}
	if app.PreviewOf != "" {
		return model.PreviewSettings{}, ErrIsPreview
	}
	was, err := org.PreviewSettings(ctx, applicationID)
	if err != nil {
		return model.PreviewSettings{}, err
	}
	next := was
	if in.Enabled != nil {
		next.Enabled = *in.Enabled
	}
	if in.Host != nil {
		next.HostID = ""
		if *in.Host != "" {
			host, err := s.ResolveHost(ctx, p, *in.Host)
			if err != nil {
				return model.PreviewSettings{}, err
			}
			next.HostID = host.ID
		}
	}
	if in.MaxCount != nil {
		next.MaxCount = *in.MaxCount
	}
	if in.MaxAgeDays != nil {
		next.MaxAgeDays = *in.MaxAgeDays
	}
	if in.CPUs != nil {
		next.CPUs = *in.CPUs
	}
	if in.Memory != nil {
		next.Memory = *in.Memory
	}
	if err := next.Validate(); err != nil {
		return model.PreviewSettings{}, err
	}
	if next.Enabled {
		if !app.Kind.Clones() {
			return model.PreviewSettings{}, ErrPreviewKind
		}
		if _, err := s.previewHost(ctx, org, next.HostID); err != nil {
			return model.PreviewSettings{}, err
		}
		if _, err := s.previewEnvironment(ctx, org, app.ProjectID, p.Actor()); err != nil {
			return model.PreviewSettings{}, err
		}
	}
	saved, err := org.SetPreviewSettings(ctx, next)
	if err != nil {
		return model.PreviewSettings{}, err
	}
	s.action(ctx, p, app.Name,
		fmt.Sprintf("preview settings of %s changed by %s", app.Name, p.Actor()))
	// Whenever the saved settings are off, not only on the change: a retry after a failed follow-up must still remove.
	if !saved.Enabled {
		if _, err := org.MarkPreviewsRemoving(ctx, applicationID, model.RemovalDisabled); err != nil {
			return model.PreviewSettings{}, err
		}
		if err := org.DeleteIdlePreviews(ctx, applicationID); err != nil {
			return model.PreviewSettings{}, err
		}
		s.startPreviewSweep(ctx)
	}
	return saved, nil
}

// previewHost returns the host previews are put on, or the refusal that says why it cannot be one: it is not
// there, it serves no wildcard domain, or it is reached through a tunnel, which would write a DNS record for every
// preview's address.
func (s *Service) previewHost(ctx context.Context, org *store.OrgStore, hostID string) (model.Host, error) {
	if hostID == "" {
		return model.Host{}, fmt.Errorf("%w: name a host", model.ErrInvalidPreview)
	}
	host, err := org.HostByID(ctx, hostID)
	if err != nil {
		return model.Host{}, err
	}
	switch {
	case host.TunnelID != "":
		return model.Host{}, ErrPreviewHostTunnel
	case !host.ProxyEnabled || host.WildcardDomain == "":
		return model.Host{}, ErrPreviewHost
	}
	return host, nil
}

// previewEnvironment returns the project's preview environment, creating it, with an action event, when the project
// has none.
func (s *Service) previewEnvironment(ctx context.Context, org *store.OrgStore, projectID, actor string) (model.Environment, error) {
	env, err := org.EnvironmentByName(ctx, projectID, model.PreviewEnvironment)
	if err == nil || !errors.Is(err, store.ErrNotFound) {
		return env, err
	}
	env, err = org.AddEnvironment(ctx, projectID, model.PreviewEnvironment)
	if err != nil {
		// Two callers enabling previews at once: the loser reads what the winner made.
		if again, readErr := org.EnvironmentByName(ctx, projectID, model.PreviewEnvironment); readErr == nil {
			return again, nil
		}
		return model.Environment{}, err
	}
	s.emit(ctx, org.OrgID(), model.Event{
		Kind: model.EventAction, Subject: model.PreviewEnvironment, Severity: model.Info, Actor: actor,
		Message: "environment " + model.PreviewEnvironment + " added by " + actor,
	})
	return env, nil
}

// previewName is the name a preview would have, refused before any row is written when it cannot be used: it is
// not an application name, or the compose project it would make is too long.
func (s *Service) previewName(ctx context.Context, org *store.OrgStore, base model.Application,
	kind model.PreviewKind, number int, label string) (string, error) {
	name, err := model.PreviewName(base.Name, kind, number, label)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrPreviewName, err)
	}
	project, err := org.ProjectByID(ctx, base.ProjectID)
	if err != nil {
		return "", err
	}
	if _, err := model.ComposeProject(project.Name, model.PreviewEnvironment, name, "00000000"); err != nil {
		return "", fmt.Errorf("%w: %v", ErrPreviewName, err)
	}
	return name, nil
}

// previewApplication builds the application a preview runs as: the base's kind, source (on the head branch), git
// source, base directory and registry, and the settings that copy keeps, on the one preview host. What it leaves
// empty -- a build host, watch paths -- is deliberate and listed in design.md.
func previewApplication(base model.Application, env model.Environment, name, branch string,
	settings model.PreviewSettings) model.Application {
	source := make(model.Source, len(base.Source)+1)
	maps.Copy(source, base.Source)
	source["ref"] = branch
	return model.Application{
		ProjectID:     base.ProjectID,
		EnvironmentID: env.ID,
		Name:          name,
		Kind:          base.Kind,
		Source:        source,
		Hosts:         []string{settings.HostID},
		SourceID:      base.SourceID,
		BaseDir:       base.BaseDir,
		RegistryID:    base.RegistryID,
		Settings:      model.PreviewSettingsFor(base.Settings, base.Name, name, base.Kind, settings.CPUs, settings.Memory),
	}
}

// validHeadCommit reports whether a pull request's head is a full commit id. model.ValidCommit accepts an
// abbreviation, which GitHub never sends for a head and which could be ambiguous in a checkout.
func validHeadCommit(sha string) bool {
	return len(sha) == 40 && model.ValidCommit(sha)
}

// skipPreview records that a pull request was left without a preview, once per pull request and reason per process.
func (s *Service) skipPreview(ctx context.Context, base model.Application, number int, reason string) {
	key := fmt.Sprintf("%s/%d/%s", base.ID, number, reason)
	if _, seen := s.previewSkips.LoadOrStore(key, true); seen {
		return
	}
	s.emit(ctx, base.OrgID, model.Event{
		Kind: model.EventPreviewSkipped, Subject: base.Name, Severity: model.Warning, Actor: PreviewActor,
		Message: fmt.Sprintf("preview of %s for pull request #%d skipped: %s", base.Name, number, reason),
	})
}

// createdMessage is the action event of a preview that was created.
func createdMessage(name, base string, pv model.Preview, actor string) string {
	if pv.Kind == model.PreviewBranch {
		return fmt.Sprintf("preview %s of %s created for branch %s by %s", name, base, pv.Ref, actor)
	}
	return fmt.Sprintf("preview %s of %s created for pull request #%d by %s", name, base, pv.Number, actor)
}

// reconcileOpen is what an open pull request means for one base application, and the one place the rule is
// written: a first sight creates the preview and deploys the head, a new head deploys it, anything else does
// nothing. manual is a request from a person, which revives a dismissed row and answers a refusal instead of
// recording it.
func (s *Service) reconcileOpen(ctx context.Context, org *store.OrgStore, base model.Application,
	settings model.PreviewSettings, repository string, pr pullRequest, actor string, manual bool) ([]model.Deployment, error) {
	if pr.HeadRepository == "" || pr.HeadRepository != repository {
		return nil, ErrPreviewFork
	}
	if !model.ValidRef(pr.HeadBranch) || !validHeadCommit(pr.HeadCommit) {
		return nil, ErrPreviewRef
	}
	existing, err := org.PreviewForPullRequest(ctx, base.ID, repository, pr.Number)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	found := err == nil
	revive := false
	if found {
		switch existing.Status {
		case model.PreviewActive:
			if existing.Commit == pr.HeadCommit {
				if !manual {
					return nil, nil
				}
				return s.queueOwed(ctx, org, existing, actor, manual)
			}
			moved, err := org.SetPreviewCommit(ctx, existing.ID, existing.Commit, pr.HeadCommit)
			if err != nil || !moved {
				return nil, err
			}
			return s.queueOwed(ctx, org, existing, actor, manual)
		case model.PreviewExpired:
			if existing.Commit == pr.HeadCommit && !manual {
				return nil, nil
			}
			revive = true
		case model.PreviewDismissed:
			if !manual {
				return nil, nil
			}
			revive = true
		default:
			return nil, nil
		}
	}
	return s.createPreview(ctx, org, base, settings, model.PreviewPullRequest, repository, pr.Number, "", pr.HeadBranch,
		pr.HeadCommit, actor, manual, revive)
}

// createPreview writes a preview and its application and queues the deploy of its head. A refusal that the poll and
// the webhook should survive is recorded as an event; a manual request gets it back.
func (s *Service) createPreview(ctx context.Context, org *store.OrgStore, base model.Application,
	settings model.PreviewSettings, kind model.PreviewKind, repository string, number int, label, branch, commit,
	actor string, manual, revive bool) ([]model.Deployment, error) {
	refuse := func(err error, reason string) ([]model.Deployment, error) {
		if manual {
			return nil, err
		}
		s.skipPreview(ctx, base, number, reason)
		return nil, nil
	}
	if !settings.Enabled {
		return nil, ErrPreviewsDisabled
	}
	// A failure that is no refusal is the caller's to log and try again, never a recorded skip.
	unmet := func(err error) ([]model.Deployment, error) {
		if !isTold(err) {
			return nil, err
		}
		return refuse(err, err.Error())
	}
	name, err := s.previewName(ctx, org, base, kind, number, label)
	if err != nil {
		return unmet(err)
	}
	if _, err := s.previewHost(ctx, org, settings.HostID); err != nil {
		return unmet(err)
	}
	env, err := s.previewEnvironment(ctx, org, base.ProjectID, actor)
	if err != nil {
		return nil, err
	}
	pv, created, err := org.CreatePreview(ctx, store.NewPreview{
		Application:       previewApplication(base, env, name, branch, settings),
		BaseApplicationID: base.ID,
		Kind:              kind,
		Repository:        repository,
		Number:            number,
		Label:             label,
		Ref:               branch,
		Commit:            commit,
		MaxCount:          settings.MaxCount,
		Revive:            revive,
	})
	switch {
	case errors.Is(err, store.ErrPreviewLimit):
		return refuse(ErrPreviewLimit, ErrPreviewLimit.Error())
	case errors.Is(err, store.ErrNameTaken):
		const taken = "the name is taken in the preview environment"
		return refuse(fmt.Errorf("%w: %s", ErrPreviewName, taken), taken)
	case err != nil:
		return nil, err
	case !created:
		if manual && pv.Status == model.PreviewActive && pv.Ref == branch &&
			(kind == model.PreviewBranch || pv.Commit == commit) {
			return s.queueOwed(ctx, org, pv, actor, manual)
		}
		return nil, nil
	}
	s.emit(ctx, base.OrgID, model.Event{
		Kind: model.EventAction, Subject: name, Severity: model.Info, Actor: actor,
		Message: createdMessage(name, base.Name, pv, actor),
	})
	return s.queueOwed(ctx, org, pv, actor, manual)
}

// queueOwed queues the deploy a preview is owed and answers as its caller needs: the rows, or, when the attempt
// fails, ErrPreviewDeploy for a manual request and nothing for the webhook and the poll, which go on. The deploy
// stays owed on a failure, and the sweep queues it.
func (s *Service) queueOwed(ctx context.Context, org *store.OrgStore, pv model.Preview, actor string,
	manual bool) ([]model.Deployment, error) {
	rows, _, err := s.queueOwedPreview(ctx, org, pv, actor)
	if err == nil {
		return rows, nil
	}
	s.log.Error("hub: deploy a preview", "preview", pv.ID, "error", err)
	if manual {
		return nil, fmt.Errorf("preview %s: %w", pv.Name, ErrPreviewDeploy)
	}
	return nil, nil
}

// queueOwedPreview queues the deploy a preview is owed, once, whoever asks: the store's row lock lets one of several
// callers do it, and the rest are told nothing was queued. The action event and the dispatch follow the commit.
func (s *Service) queueOwedPreview(ctx context.Context, org *store.OrgStore, pv model.Preview,
	actor string) ([]model.Deployment, bool, error) {
	rows, queued, err := org.QueueOwedPreviewDeploy(ctx, pv.ID, actor)
	if err != nil || !queued {
		return nil, false, err
	}
	s.announceDeployments(ctx, org.OrgID(), pv.Name, "deploy of", actor, rows)
	return rows, true, nil
}

// closePullRequest is what a pull request that is not open means: an active preview of it goes to removing, a kept
// dismissed or expired row is deleted. The rows are found by the repository they were created from and the number,
// whatever the settings and the applications' sources say by now.
func (s *Service) closePullRequest(ctx context.Context, org *store.OrgStore, repository string, number int,
	actor string) error {
	rows, err := org.PullRequestPreviews(ctx, repository, number)
	if err != nil {
		return err
	}
	removing := false
	for _, pv := range rows {
		switch pv.Status {
		case model.PreviewActive:
			moved, err := org.MarkPreviewRemoving(ctx, pv.ID, model.RemovalClosed)
			if err != nil {
				return err
			}
			if moved {
				removing = true
				s.emit(ctx, org.OrgID(), model.Event{
					Kind: model.EventAction, Subject: pv.Name, Severity: model.Info, Actor: actor,
					Message: fmt.Sprintf("preview %s of %s removal requested by %s: pull request closed",
						pv.Name, s.previewBaseName(ctx, org, pv), actor),
				})
			}
		case model.PreviewDismissed, model.PreviewExpired:
			if _, err := org.DeleteIdlePreview(ctx, pv.ID); err != nil {
				return err
			}
		}
	}
	if removing {
		s.startPreviewSweep(ctx)
	}
	return nil
}

// previewBases returns the base applications a pull request of repository into baseBranch is previewed for: cloned
// with this git source, previews enabled, the repository the pull request's, the source ref the branch it targets.
func (s *Service) previewBases(ctx context.Context, org *store.OrgStore, sourceID, repository,
	baseBranch string) ([]baseWithSettings, error) {
	apps, err := org.ListApplications(ctx, store.ApplicationFilter{SourceID: sourceID})
	if err != nil {
		return nil, err
	}
	var out []baseWithSettings
	for _, app := range apps {
		if app.PreviewOf != "" || !app.Kind.Clones() {
			continue
		}
		source := model.DeploySourceOf(app.Source)
		if got, ok := model.GitHubRepository(source.URL); !ok || got != repository || source.Ref != baseBranch {
			continue
		}
		settings, err := org.PreviewSettings(ctx, app.ID)
		if err != nil {
			return nil, err
		}
		if settings.Enabled {
			out = append(out, baseWithSettings{app: app, settings: settings})
		}
	}
	return out, nil
}

// baseWithSettings is a base application with the preview settings that turned it on.
type baseWithSettings struct {
	app      model.Application
	settings model.PreviewSettings
}

// reconcilePullRequest is the one rule the webhook and the poll share: an open pull request is reconciled against
// every base application it is previewed for, a closed one closes its previews. A failure of one base does not stop the
// others: it returns what it queued and the first such failure, and logs the rest.
func (s *Service) reconcilePullRequest(ctx context.Context, org *store.OrgStore, sourceID, repository string,
	pr pullRequest, actor string) ([]model.Deployment, error) {
	if !pr.Open {
		return nil, s.closePullRequest(ctx, org, repository, pr.Number, actor)
	}
	if pr.BaseRepository != "" && pr.BaseRepository != repository {
		return nil, nil
	}
	bases, err := s.previewBases(ctx, org, sourceID, repository, pr.BaseBranch)
	if err != nil {
		return nil, err
	}
	var queued []model.Deployment
	var failed error
	for _, b := range bases {
		rows, err := s.reconcileOpen(ctx, org, b.app, b.settings, repository, pr, actor, false)
		switch {
		case errors.Is(err, ErrPreviewFork):
			continue
		case errors.Is(err, ErrPreviewRef):
			s.skipPreview(ctx, b.app, pr.Number, err.Error())
			continue
		case err != nil && failed == nil:
			failed = err
		case err != nil:
			s.log.Error("hub: preview a pull request", "application", b.app.ID, "number", pr.Number, "error", err)
		}
		queued = append(queued, rows...)
	}
	return queued, failed
}

// PreviewFilter narrows a list of previews by names or ids. An application needs its project and environment, and an
// environment its project; Service.Previews is the one place that says so.
type PreviewFilter struct {
	Project     string
	Environment string
	Application string
}

// Previews lists the previews of the organization the principal reaches, oldest first, with their addresses.
func (s *Service) Previews(ctx context.Context, p model.Principal, f PreviewFilter) ([]model.Preview, error) {
	if (f.Application != "" && (f.Project == "" || f.Environment == "")) || (f.Environment != "" && f.Project == "") {
		return nil, ErrPreviewFilter
	}
	org := s.org(p)
	var sf store.PreviewFilter
	if f.Project != "" {
		project, err := s.ResolveProject(ctx, p, f.Project)
		if err != nil {
			return nil, err
		}
		sf.ProjectID = project.ID
		if f.Environment != "" {
			env, err := s.ResolveEnvironment(ctx, p, project.ID, f.Environment)
			if err != nil {
				return nil, err
			}
			sf.EnvironmentID = env.ID
			if f.Application != "" {
				app, err := s.ResolveApplication(ctx, p, env.ID, f.Application)
				if err != nil {
					return nil, err
				}
				sf.BaseApplicationID = app.ID
			}
		}
	}
	rows, err := org.Previews(ctx, sf)
	if err != nil {
		return nil, err
	}
	out := make([]model.Preview, 0, len(rows))
	for _, pv := range rows {
		if reaches(p, pv.ProjectID) == nil {
			out = append(out, pv)
		}
	}
	return out, s.fillPreviewURLs(ctx, org, out)
}

// Preview returns one preview, or store.ErrNotFound for one in a project the principal does not reach.
func (s *Service) Preview(ctx context.Context, p model.Principal, id string) (model.Preview, error) {
	org := s.org(p)
	pv, err := org.PreviewByID(ctx, id)
	if err != nil {
		return model.Preview{}, err
	}
	if err := reaches(p, pv.ProjectID); err != nil {
		return model.Preview{}, err
	}
	rows := []model.Preview{pv}
	if err := s.fillPreviewURLs(ctx, org, rows); err != nil {
		return model.Preview{}, err
	}
	return rows[0], nil
}

// fillPreviewURLs sets URL on every preview from one read of the organization's domains: the scheme and the name of
// its application's primary domain, and "" before it has one.
func (s *Service) fillPreviewURLs(ctx context.Context, org *store.OrgStore, rows []model.Preview) error {
	if len(rows) == 0 {
		return nil
	}
	domains, err := org.ListDomains(ctx)
	if err != nil {
		return err
	}
	primary := make(map[string]model.Domain)
	for _, d := range domains {
		if held, ok := primary[d.ApplicationID]; !ok || (d.Primary && !held.Primary) {
			primary[d.ApplicationID] = d
		}
	}
	for i := range rows {
		d, ok := primary[rows[i].ApplicationID]
		if !ok || rows[i].ApplicationID == "" {
			continue
		}
		scheme := "http"
		if model.ServeTLS(d.Domain, d.TLS) {
			scheme = "https"
		}
		rows[i].URL = scheme + "://" + d.Domain
	}
	return nil
}

// CreatePreview makes a pull request preview or a branch preview by hand. It needs the operate right in the base
// application's project, which the principal already has by the time the API's act scope has let it in.
func (s *Service) CreatePreview(ctx context.Context, p model.Principal, req PreviewRequest) (model.Preview, error) {
	org := s.org(p)
	base, err := org.ApplicationByID(ctx, req.ApplicationID)
	if err != nil {
		return model.Preview{}, err
	}
	if err := mayOperate(p, base.ProjectID); err != nil {
		return model.Preview{}, err
	}
	if err := refuseAct(); err != nil {
		return model.Preview{}, err
	}
	if base.PreviewOf != "" {
		return model.Preview{}, ErrIsPreview
	}
	if (req.PullRequest > 0) == (req.Branch != "") {
		return model.Preview{}, ErrPreviewRequest
	}
	settings, err := org.PreviewSettings(ctx, base.ID)
	if err != nil {
		return model.Preview{}, err
	}
	if !settings.Enabled {
		return model.Preview{}, ErrPreviewsDisabled
	}
	if req.Branch != "" {
		return s.createBranchPreview(ctx, p, org, base, settings, req)
	}
	repository, ok := githubRepositoryOf(base)
	if !ok || base.SourceID == "" {
		return model.Preview{}, ErrPreviewSource
	}
	src, err := org.GitSourceByID(ctx, base.SourceID)
	if err != nil {
		return model.Preview{}, err
	}
	if src.Kind != model.GitHubAppSource {
		return model.Preview{}, ErrPreviewSource
	}
	pr, err := s.readPullRequest(ctx, org, base.SourceID, repository, req.PullRequest)
	if err != nil {
		return model.Preview{}, err
	}
	switch {
	case !pr.Open:
		return model.Preview{}, ErrPreviewClosed
	case pr.BaseBranch != model.DeploySourceOf(base.Source).Ref:
		return model.Preview{}, ErrPreviewBase
	}
	if _, err := s.reconcileOpen(ctx, org, base, settings, repository, pr, p.Actor(), true); err != nil {
		return model.Preview{}, err
	}
	pv, err := org.PreviewForPullRequest(ctx, base.ID, repository, req.PullRequest)
	if err != nil {
		return model.Preview{}, err
	}
	return s.Preview(ctx, p, pv.ID)
}

// createBranchPreview makes a preview of a branch, named by a label that is checked and never taken from the branch,
// and queues the deploy of the branch's head.
func (s *Service) createBranchPreview(ctx context.Context, p model.Principal, org *store.OrgStore,
	base model.Application, settings model.PreviewSettings, req PreviewRequest) (model.Preview, error) {
	if !model.ValidRef(req.Branch) {
		return model.Preview{}, fmt.Errorf("%q: %w", req.Branch, ErrPreviewRef)
	}
	if !base.Kind.Clones() {
		return model.Preview{}, ErrPreviewKind
	}
	_, err := s.createPreview(ctx, org, base, settings, model.PreviewBranch, "", 0, req.Label, req.Branch, "",
		p.Actor(), true, false)
	if err != nil {
		return model.Preview{}, err
	}
	rows, err := org.Previews(ctx, store.PreviewFilter{BaseApplicationID: base.ID})
	if err != nil {
		return model.Preview{}, err
	}
	for _, pv := range rows {
		if pv.Kind == model.PreviewBranch && pv.Label == req.Label {
			if pv.Ref != req.Branch {
				return model.Preview{}, ErrPreviewLabelTaken
			}
			return s.Preview(ctx, p, pv.ID)
		}
	}
	return model.Preview{}, fmt.Errorf("preview %q: %w", req.Label, store.ErrNotFound)
}

// RemovePreview asks for a preview to be taken down. The row goes to removing and the sweep does the rest, so the
// answer does not wait on a host; a kept dismissed or expired row is simply deleted.
func (s *Service) RemovePreview(ctx context.Context, p model.Principal, id string) (model.Preview, error) {
	org := s.org(p)
	pv, err := org.PreviewByID(ctx, id)
	if err != nil {
		return model.Preview{}, err
	}
	if err := mayOperate(p, pv.ProjectID); err != nil {
		return model.Preview{}, err
	}
	if err := refuseAct(); err != nil {
		return model.Preview{}, err
	}
	switch pv.Status {
	case model.PreviewDismissed, model.PreviewExpired:
		if _, err := org.DeleteIdlePreview(ctx, pv.ID); err != nil {
			return model.Preview{}, err
		}
	case model.PreviewActive:
		if _, err := org.MarkPreviewRemoving(ctx, pv.ID, model.RemovalDismissed); err != nil {
			return model.Preview{}, err
		}
		s.startPreviewSweep(ctx)
	}
	s.action(ctx, p, pv.Name, fmt.Sprintf("preview %s of %s removal requested by %s", pv.Name,
		s.previewBaseName(ctx, org, pv), p.Actor()))
	got, err := org.PreviewByID(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return pv, nil
	}
	return got, err
}

// previewBaseName is the name of a preview's base application, or its id when it cannot be read.
func (s *Service) previewBaseName(ctx context.Context, org *store.OrgStore, pv model.Preview) string {
	if base, err := org.ApplicationByID(context.WithoutCancel(ctx), pv.BaseApplicationID); err == nil {
		return base.Name
	}
	return pv.BaseApplicationID
}

// githubRepositoryOf is the GitHub repository an application's source url names.
func githubRepositoryOf(app model.Application) (string, bool) {
	return model.GitHubRepository(model.DeploySourceOf(app.Source).URL)
}

// refuseTunnelOnPreviewHost is ErrHostHasPreviews for a host previews are tied to.
func (s *Service) refuseTunnelOnPreviewHost(ctx context.Context, p model.Principal, host model.Host) error {
	tied, err := s.org(p).PreviewHost(ctx, host.ID)
	if err != nil {
		return err
	}
	if tied {
		return ErrHostHasPreviews
	}
	return nil
}
