package tracker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The labels that mark what the loop did with a task, signals for people the
// loop never reads to choose a task.
const (
	// workingLabel is on a task while an agent runs on it.
	workingLabel = "smith:working"
	// failedLabel is on a task the loop skipped and handed to a human.
	failedLabel = "smith:failed"
	// reviewingLabel is on a spec, or a standalone task, while its review runs.
	reviewingLabel = "smith:reviewing"
	// reviewedLabel is on a spec, or a standalone task, once its review is done.
	reviewedLabel = "smith:reviewed"
)

// PresetPrefix leads a label that chooses the preset a task runs on. It is
// smith's own, like the marks, not a triage label a repo file can rename.
const PresetPrefix = "preset:"

// IsMark reports whether name is one of the labels the loop marks its own
// work with, which no triage label may share.
func IsMark(name string) bool {
	return name == workingLabel || name == failedLabel || name == reviewingLabel || name == reviewedLabel
}

// The issue fields read for a spec and for a task.
const (
	specFields = "number,title,state,labels,body,subIssues,url,parent,comments"
	taskFields = "number,title,state,labels,body,blockedBy,subIssues,url"
)

// linkedQuery reads one page of an issue's linked issues over the connection
// named by its %s verb, in the repo gh resolves for the working directory.
const linkedQuery = `query($owner: String!, $repo: String!, $number: Int!, $endCursor: String) {
  repository(owner: $owner, name: $repo) {
    issue(number: $number) {
      %s(first: 100, after: $endCursor) {
        nodes { number state url }
        pageInfo { hasNextPage endCursor }
      }
    }
  }
}`

// labelLimit is the most labels Labels reads, far past any repo's triage set.
const labelLimit = 1000

// notFoundMark is how gh says an issue number resolves to nothing.
const notFoundMark = "Could not resolve to an issue"

// authExitCode is gh's documented exit status for a command that needs
// authentication it does not have.
const authExitCode = 4

// authMarks are how gh says GitHub refused the token it sent.
var authMarks = []string{"Bad credentials", "HTTP 401"}

// missingLabelMark matches how gh says an issue edit names a label the repo
// does not have, capturing the label's name.
var missingLabelMark = regexp.MustCompile(`'([^']+)' not found`)

// Runner launches a command on the operator's machine. It is the boundary gh
// is reached through, injected so a test can stand in for gh.
type Runner interface {
	// Run launches name with args, wiring the given stdin/stdout/stderr, and
	// returns the process error.
	Run(ctx context.Context, name string, args []string, stdin io.Reader, stdout, stderr io.Writer) error
}

// GitHub is the tracker over GitHub Issues, reached through the gh CLI in the
// repo smith is run from. It reads specs and their tasks, and writes only the
// labels that mark the task an agent is working or the loop gave up on, and
// the comments the loop asks it to post.
type GitHub struct {
	gh     Runner
	labels Labels
}

// NewGitHub returns the GitHub tracker reaching gh through runner, telling
// specs and who a task is for apart by labels.
func NewGitHub(runner Runner, labels Labels) GitHub {
	return GitHub{gh: runner, labels: labels}
}

// issue is the part of gh's issue JSON the tracker reads.
type issue struct {
	Number    int        `json:"number"`
	Title     string     `json:"title"`
	State     string     `json:"state"`
	URL       string     `json:"url"`
	Body      string     `json:"body"`
	Labels    []label    `json:"labels"`
	SubIssues connection `json:"subIssues"`
	BlockedBy connection `json:"blockedBy"`
	Parent    *parent    `json:"parent"`
	Comments  []comment  `json:"comments"`
}

// comment is a comment as gh lists it on an issue. gh's id is a node id, so
// the numeric one is read from the comment's URL.
type comment struct {
	URL  string `json:"url"`
	Body string `json:"body"`
}

// commentsOf returns the comments of the issue with the numeric ids edits
// name, leaving out any whose URL carries none.
func (i issue) commentsOf() []Comment {
	var comments []Comment
	for _, c := range i.Comments {
		_, id, found := strings.Cut(c.URL, "#issuecomment-")
		n, err := strconv.ParseInt(id, 10, 64)
		if found && err == nil {
			comments = append(comments, Comment{ID: n, Body: c.Body})
		}
	}
	return comments
}

// parent is the spec an issue is a sub-issue of, as gh gives it.
type parent struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	URL    string `json:"url"`
}

// connection is a list of linked issues as gh's issue view gives it: at most
// one page of them, and how many there are in all.
type connection struct {
	Nodes      []issueNode `json:"nodes"`
	TotalCount int         `json:"totalCount"`
}

// linkedPage is GitHub's answer for one page of an issue's linked issues.
type linkedPage struct {
	Data struct {
		Repository struct {
			Issue map[string]struct {
				Nodes    []issueNode `json:"nodes"`
				PageInfo struct {
					HasNextPage bool   `json:"hasNextPage"`
					EndCursor   string `json:"endCursor"`
				} `json:"pageInfo"`
			} `json:"issue"`
		} `json:"repository"`
	} `json:"data"`
}

// label is a label as gh lists it on an issue.
type label struct {
	Name string `json:"name"`
}

// issueNode is a linked issue as gh lists it under another.
type issueNode struct {
	Number int    `json:"number"`
	State  string `json:"state"`
	URL    string `json:"url"`
}

// repoView is the part of gh's repo JSON the tracker reads.
type repoView struct {
	NameWithOwner string `json:"nameWithOwner"`
}

// Local returns the number of the issue ref names in the repo gh resolves
// for the working directory, refusing an issue in any other repo so a spec
// there is never worked as the same-numbered one here.
func (g GitHub) Local(ctx context.Context, ref Ref) (int, error) {
	if ref.Repo == "" {
		return ref.Number, nil
	}
	var stdout, stderr bytes.Buffer
	if err := g.gh.Run(ctx, "gh", []string{"repo", "view", "--json", "nameWithOwner"}, nil, &stdout, &stderr); err != nil {
		return 0, failure(stderr.String(), err)
	}
	var here repoView
	if err := json.Unmarshal(stdout.Bytes(), &here); err != nil {
		return 0, fmt.Errorf("read gh's answer for the current repo: %w", err)
	}
	if ref.in(here.NameWithOwner).Repo != "" {
		return 0, &ForeignError{Ref: ref, Repo: here.NameWithOwner}
	}
	return ref.Number, nil
}

// Execution reads issue number as an execution: a spec, carrying the spec
// label or with sub-issues, and its sub-issues, those its "## Tasks" checklist lists first and in that order,
// then the rest as GitHub holds them; or any other issue as a task alone, under
// its immediate parent when it has one and under itself otherwise. A task's blockers are its blocked-by links and the issues its
// "## Blocked by" section names.
func (g GitHub) Execution(ctx context.Context, number int) (Execution, error) {
	discovery, err := g.Discover(ctx, number)
	if err != nil {
		return Execution{}, err
	}
	return g.Read(ctx, discovery)
}

// Discovery holds the issue and relationships that identify an execution before triage.
type Discovery struct {
	viewed     issue
	head       issue
	filedUnder []int
}

// WorkBranchIssue returns the number and title that name the work branch.
func (d Discovery) WorkBranchIssue() (int, string) {
	return d.head.Number, d.head.Title
}

// Discover finds the immediate parent of a child task or the named issue itself when it has children or no parent.
func (g GitHub) Discover(ctx context.Context, number int) (Discovery, error) {
	viewed, err := g.view(ctx, Ref{Number: number}, specFields)
	if err != nil {
		return Discovery{}, err
	}
	filedUnder, err := g.partOf(ctx, number)
	if err != nil {
		return Discovery{}, err
	}
	head := viewed
	if !viewed.hasChildren() && len(filedUnder) == 0 {
		head, err = g.branchIssue(ctx, viewed)
		if err != nil {
			return Discovery{}, err
		}
	}
	return Discovery{viewed: viewed, head: head, filedUnder: filedUnder}, nil
}

// Read applies the selected triage labels to a discovery and reads its tasks and blockers.
func (g GitHub) Read(ctx context.Context, d Discovery) (Execution, error) {
	spec, filedUnder := d.viewed, d.filedUnder
	number := spec.Number
	if !spec.isSpec(g.labels) && len(filedUnder) == 0 {
		return g.single(ctx, d)
	}
	if d.head.Number != number {
		return Execution{}, fmt.Errorf("#%d belongs to #%d but the selected spec label %q makes #%d a spec on its own branch", number, d.head.Number, g.labels.Spec, number)
	}
	subIssues, err := g.linked(ctx, number, "subIssues", spec.SubIssues)
	if err != nil {
		return Execution{}, err
	}
	repo := spec.repo()
	children := make([]int, 0, len(subIssues))
	for _, node := range subIssues {
		child := node.ref().in(repo)
		if child.Repo != "" {
			return Execution{}, &ForeignError{Ref: child, Repo: repo}
		}
		children = append(children, child.Number)
	}
	for _, n := range filedUnder {
		if !slices.Contains(children, n) {
			children = append(children, n)
		}
	}
	issues := map[int]issue{}
	for _, n := range children {
		task, err := g.task(ctx, n)
		if err != nil {
			return Execution{}, fmt.Errorf("read task of spec #%d: %w", number, err)
		}
		issues[n] = task
	}
	tasks := make([]Task, 0, len(children))
	for _, n := range listedOrder(localNumbers(listedTasks(spec.Body), repo), children) {
		blockers, err := g.blockers(ctx, repo, issues[n], issues)
		if err != nil {
			return Execution{}, err
		}
		tasks = append(tasks, Task{Number: n, Title: issues[n].Title, Open: isOpen(issues[n].State), For: issues[n].audience(g.labels), Blockers: blockers, Labels: issues[n].labelNames(), Working: issues[n].labelled(workingLabel), Presets: issues[n].presets(), Body: issues[n].Body})
	}
	return Execution{Number: spec.Number, Title: spec.Title, Tasks: tasks, Reviewed: spec.labelled(reviewedLabel), Reviewing: spec.labelled(reviewingLabel), Comments: spec.commentsOf()}, nil
}

// single reads the task viewed as an execution of that task alone, whose
// work branch is named after its parent when it has one and after itself
// otherwise. A parent in another repo is refused.
func (g GitHub) single(ctx context.Context, d Discovery) (Execution, error) {
	viewed, head := d.viewed, d.head
	only, err := g.Task(ctx, viewed.Number)
	if err != nil {
		return Execution{}, err
	}
	if head.Number == only.Number {
		return Execution{Number: only.Number, Title: only.Title, Single: true, Tasks: []Task{only}, Reviewed: viewed.labelled(reviewedLabel), Reviewing: viewed.labelled(reviewingLabel), Comments: viewed.commentsOf()}, nil
	}
	return Execution{Number: head.Number, Title: head.Title, Single: true, Tasks: []Task{only}}, nil
}

// branchIssue returns the immediate parent of a task, or the task itself.
func (g GitHub) branchIssue(ctx context.Context, viewed issue) (issue, error) {
	if viewed.Parent == nil {
		if n, _ := fallbackLinks(viewed.Body); n != 0 {
			head, err := g.view(ctx, Ref{Number: n}, "number,title")
			if err != nil {
				return issue{}, fmt.Errorf("read the parent #%d of task #%d: %w", n, viewed.Number, err)
			}
			return head, nil
		}
		return viewed, nil
	}
	repo := viewed.repo()
	if ref := (issueNode{Number: viewed.Parent.Number, URL: viewed.Parent.URL}).ref().in(repo); ref.Repo != "" {
		return issue{}, &ForeignError{Ref: ref, Repo: repo}
	}
	return issue{Number: viewed.Parent.Number, Title: viewed.Parent.Title}, nil
}

// Task reads issue number as a task as it stands now, with its blockers,
// whatever it has become since: one that has gained sub-issues or the spec
// label is still that task, meant for nobody.
func (g GitHub) Task(ctx context.Context, number int) (Task, error) {
	task, err := g.task(ctx, number)
	if err != nil {
		return Task{}, err
	}
	blockers, err := g.blockers(ctx, task.repo(), task, nil)
	if err != nil {
		return Task{}, err
	}
	return Task{Number: task.Number, Title: task.Title, Open: isOpen(task.State), For: task.audience(g.labels), Blockers: blockers, Labels: task.labelNames(), Working: task.labelled(workingLabel), Presets: task.presets()}, nil
}

// partOf returns the numbers of the issues whose body says, in the "Part of"
// line a gh without --parent left in its place, that they are part of issue
// number.
func (g GitHub) partOf(ctx context.Context, number int) ([]int, error) {
	line := fmt.Sprintf("Part of #%d", number)
	args := []string{"issue", "list", "--state", "all", "--limit", "1000", "--search", strconv.Quote(line) + " in:body", "--json", "number,body"}
	var stdout, stderr bytes.Buffer
	if err := g.gh.Run(ctx, "gh", args, nil, &stdout, &stderr); err != nil {
		return nil, failure(stderr.String(), err)
	}
	var found []issue
	if err := json.Unmarshal(stdout.Bytes(), &found); err != nil {
		return nil, fmt.Errorf("read gh's answer for the issues part of #%d: %w", number, err)
	}
	var numbers []int
	for _, i := range found {
		if parent, _ := fallbackLinks(i.Body); parent == number && i.Number != number {
			numbers = append(numbers, i.Number)
		}
	}
	slices.Sort(numbers)
	return numbers, nil
}

// task reads task number with every issue linked as blocking it.
func (g GitHub) task(ctx context.Context, number int) (issue, error) {
	task, err := g.view(ctx, Ref{Number: number}, taskFields)
	if err != nil {
		return issue{}, err
	}
	task.BlockedBy.Nodes, err = g.linked(ctx, number, "blockedBy", task.BlockedBy)
	if err != nil {
		return issue{}, err
	}
	return task, nil
}

// Start labels task number as worked, while an agent runs on it, and clears
// any failed mark an earlier run left.
func (g GitHub) Start(ctx context.Context, number int) error {
	return g.edit(ctx, number, []string{workingLabel}, []string{failedLabel})
}

// Stop removes the label that marks task number as worked.
func (g GitHub) Stop(ctx context.Context, number int) error {
	return g.edit(ctx, number, nil, []string{workingLabel})
}

// Fail hands task number to a human, marked as failed: it is no longer
// worked or carrying the agent label, but carries the human label.
func (g GitHub) Fail(ctx context.Context, number int) error {
	return g.edit(ctx, number, []string{g.labels.Human, failedLabel}, []string{workingLabel, g.labels.Agent})
}

// StartReview labels issue number as under review, while its review runs.
func (g GitHub) StartReview(ctx context.Context, number int) error {
	return g.edit(ctx, number, []string{reviewingLabel}, nil)
}

// StopReview removes the label that marks issue number as under review.
func (g GitHub) StopReview(ctx context.Context, number int) error {
	return g.edit(ctx, number, nil, []string{reviewingLabel})
}

// MarkReviewed labels issue number as reviewed, so no run reviews it again.
func (g GitHub) MarkReviewed(ctx context.Context, number int) error {
	return g.edit(ctx, number, []string{reviewedLabel}, nil)
}

// Labels returns the names of the labels the repo gh resolves for the working
// directory has, up to labelLimit of them.
func (g GitHub) Labels(ctx context.Context) ([]string, error) {
	var stdout, stderr bytes.Buffer
	args := []string{"label", "list", "--limit", strconv.Itoa(labelLimit), "--json", "name"}
	if err := g.gh.Run(ctx, "gh", args, nil, &stdout, &stderr); err != nil {
		return nil, failure(stderr.String(), err)
	}
	var listed []label
	if err := json.Unmarshal(stdout.Bytes(), &listed); err != nil {
		return nil, fmt.Errorf("read gh's answer for the repo's labels: %w", err)
	}
	names := make([]string, 0, len(listed))
	for _, l := range listed {
		names = append(names, l.Name)
	}
	return names, nil
}

// Comment posts body as a comment on issue number, as it is given.
func (g GitHub) Comment(ctx context.Context, number int, body string) error {
	if stderr, err := g.run(ctx, []string{"issue", "comment", strconv.Itoa(number), "--body", body}); err != nil {
		return failure(stderr, err)
	}
	return nil
}

// Post posts body as a comment on issue number and returns the comment's id.
func (g GitHub) Post(ctx context.Context, number int, body string) (int64, error) {
	var stdout, stderr bytes.Buffer
	if err := g.gh.Run(ctx, "gh", []string{"issue", "comment", strconv.Itoa(number), "--body", body}, nil, &stdout, &stderr); err != nil {
		return 0, failure(stderr.String(), err)
	}
	_, id, found := strings.Cut(strings.TrimSpace(stdout.String()), "#issuecomment-")
	n, err := strconv.ParseInt(id, 10, 64)
	if !found || err != nil {
		return 0, fmt.Errorf("read the id of the comment on #%d from gh's answer %q", number, strings.TrimSpace(stdout.String()))
	}
	return n, nil
}

// EditComment replaces the body of the comment with the given id, in the repo
// gh resolves for the working directory.
func (g GitHub) EditComment(ctx context.Context, id int64, body string) error {
	args := []string{"api", "-X", "PATCH", "repos/{owner}/{repo}/issues/comments/" + strconv.FormatInt(id, 10), "-f", "body=" + body}
	if stderr, err := g.run(ctx, args); err != nil {
		return failure(stderr, err)
	}
	return nil
}

// File creates task as a sub-issue of issue parent, labelled for the audience
// it is meant for and blocked by the issues it names, and returns its number.
// A gh without the flags that link them gets the same links as lines at the
// head of the body.
func (g GitHub) File(ctx context.Context, parent int, task NewTask) (int, error) {
	label := g.labels.Agent
	if task.For == Human {
		label = g.labels.Human
	}
	create := func(body string, links []string) (int, string, error) {
		args := append([]string{"issue", "create", "--title", task.Title, "--body", body, "--label", label}, links...)
		var stdout, stderr bytes.Buffer
		if err := g.gh.Run(ctx, "gh", args, nil, &stdout, &stderr); err != nil {
			return 0, stderr.String(), err
		}
		ref, err := ParseRef(strings.TrimSpace(stdout.String()))
		if err != nil {
			return 0, "", fmt.Errorf("read the number of the task filed under #%d from gh's answer: %w", parent, err)
		}
		return ref.Number, "", nil
	}
	links := []string{"--parent", strconv.Itoa(parent)}
	for _, n := range task.BlockedBy {
		links = append(links, "--blocked-by", strconv.Itoa(n))
	}
	number, stderr, err := create(task.Body, links)
	if err != nil && strings.Contains(stderr, "unknown flag") {
		lines := fmt.Sprintf("Part of #%d\n", parent)
		for _, n := range task.BlockedBy {
			lines += fmt.Sprintf("Blocked by #%d\n", n)
		}
		number, stderr, err = create(lines+"\n"+task.Body, nil)
	}
	if err != nil {
		if stderr == "" {
			return 0, err
		}
		return 0, failure(stderr, err)
	}
	return number, nil
}

// edit adds and removes labels on issue number in one gh issue edit. Each time
// gh reports a label the repo does not have, it creates that label and retries
// the edit, once per label, since gh names only one missing label at a time.
func (g GitHub) edit(ctx context.Context, number int, add, remove []string) error {
	args := []string{"issue", "edit", strconv.Itoa(number)}
	for _, name := range add {
		args = append(args, "--add-label", name)
	}
	for _, name := range remove {
		args = append(args, "--remove-label", name)
	}
	var created []string
	for {
		stderr, err := g.run(ctx, args)
		if err == nil {
			return nil
		}
		missing := missingLabelMark.FindStringSubmatch(stderr)
		if missing == nil || slices.Contains(created, missing[1]) {
			return failure(stderr, err)
		}
		if stderr, err := g.run(ctx, []string{"label", "create", missing[1]}); err != nil {
			return failure(stderr, err)
		}
		created = append(created, missing[1])
	}
}

// run runs gh with args for its effect alone, returning what gh said on
// stderr and the process error.
func (g GitHub) run(ctx context.Context, args []string) (string, error) {
	var stderr bytes.Buffer
	err := g.gh.Run(ctx, "gh", args, nil, io.Discard, &stderr)
	return stderr.String(), err
}

// failure is the error for a gh run that failed with err after saying stderr:
// an AuthError when gh could not authenticate, and an UnavailableError
// otherwise.
func failure(stderr string, err error) error {
	var exit interface{ ExitCode() int }
	if errors.As(err, &exit) && exit.ExitCode() == authExitCode {
		return &AuthError{Tool: "gh", Detail: stderr, Err: err}
	}
	for _, mark := range authMarks {
		if strings.Contains(stderr, mark) {
			return &AuthError{Tool: "gh", Detail: stderr, Err: err}
		}
	}
	return &UnavailableError{Tool: "gh", Detail: stderr, Err: err}
}

// blockers returns what blocks task in repo: its blocked-by links, then the
// issues its body names that are not already linked. A named issue's state
// comes from the spec's own tasks when it is one of them, and from gh, in the
// repo it names, otherwise.
func (g GitHub) blockers(ctx context.Context, repo string, task issue, tasks map[int]issue) ([]Blocker, error) {
	var blockers []Blocker
	seen := map[Ref]bool{}
	for _, node := range task.BlockedBy.Nodes {
		ref := node.ref().in(repo)
		seen[ref] = true
		blockers = append(blockers, Blocker{Repo: ref.Repo, Number: ref.Number, Open: isOpen(node.State)})
	}
	for _, ref := range blockersIn(task.Body) {
		ref = ref.in(repo)
		if seen[ref] {
			continue
		}
		seen[ref] = true
		named, ok := tasks[ref.Number]
		if !ok || ref.Repo != "" {
			var err error
			named, err = g.view(ctx, ref, "number,state")
			if err != nil {
				return nil, fmt.Errorf("read blocker %s of #%d: %w", ref, task.Number, err)
			}
		}
		blockers = append(blockers, Blocker{Repo: ref.Repo, Number: ref.Number, Open: isOpen(named.State)})
	}
	return blockers, nil
}

// view reads the fields of the issue ref names through gh, in the repo it
// names or the current one, telling an issue gh has no record of apart from
// gh not being usable at all.
func (g GitHub) view(ctx context.Context, ref Ref, fields string) (issue, error) {
	args := []string{"issue", "view", strconv.Itoa(ref.Number)}
	if ref.Repo != "" {
		args = append(args, "-R", ref.Repo)
	}
	var stdout, stderr bytes.Buffer
	if err := g.gh.Run(ctx, "gh", append(args, "--json", fields), nil, &stdout, &stderr); err != nil {
		if strings.Contains(stderr.String(), notFoundMark) {
			return issue{}, &NotFoundError{Number: ref.Number}
		}
		return issue{}, failure(stderr.String(), err)
	}
	var got issue
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		return issue{}, fmt.Errorf("read gh's answer for %s: %w", ref, err)
	}
	return got, nil
}

// linked returns every issue linked to issue number over the named connection.
// When gh's view holds only the first page of them, it reads them all again
// page by page, so a cut-off list is never taken for the whole one.
func (g GitHub) linked(ctx context.Context, number int, name string, viewed connection) ([]issueNode, error) {
	if len(viewed.Nodes) >= viewed.TotalCount {
		return viewed.Nodes, nil
	}
	var nodes []issueNode
	cursor := ""
	for {
		page, err := g.linkedPage(ctx, number, name, cursor)
		if err != nil {
			return nil, err
		}
		got, ok := page.Data.Repository.Issue[name]
		if !ok {
			return nil, fmt.Errorf("read %s of #%d: gh's answer holds none", name, number)
		}
		nodes = append(nodes, got.Nodes...)
		if !got.PageInfo.HasNextPage {
			return nodes, nil
		}
		cursor = got.PageInfo.EndCursor
	}
}

// linkedPage reads the page of issue number's linked issues over the named
// connection that follows cursor, or the first page when cursor is empty.
func (g GitHub) linkedPage(ctx context.Context, number int, name, cursor string) (linkedPage, error) {
	args := []string{"api", "graphql",
		"-F", "owner={owner}", "-F", "repo={repo}", "-F", "number=" + strconv.Itoa(number),
		"-f", "query=" + fmt.Sprintf(linkedQuery, name)}
	if cursor != "" {
		args = append(args, "-f", "endCursor="+cursor)
	}
	var stdout, stderr bytes.Buffer
	if err := g.gh.Run(ctx, "gh", args, nil, &stdout, &stderr); err != nil {
		return linkedPage{}, failure(stderr.String(), err)
	}
	var page linkedPage
	if err := json.Unmarshal(stdout.Bytes(), &page); err != nil {
		return linkedPage{}, fmt.Errorf("read gh's answer for the %s of #%d: %w", name, number, err)
	}
	return page, nil
}

// labelled reports whether the issue carries the label called name.
func (i issue) labelled(name string) bool {
	return slices.Contains(i.Labels, label{Name: name})
}

// labelNames returns the name of each label the issue carries, in label order.
func (i issue) labelNames() []string {
	var names []string
	for _, l := range i.Labels {
		names = append(names, l.Name)
	}
	return names
}

// presets returns the name each of the issue's preset: labels carries, in
// label order, or nil when it carries none.
func (i issue) presets() []string {
	var names []string
	for _, l := range i.Labels {
		if name, ok := strings.CutPrefix(l.Name, PresetPrefix); ok {
			names = append(names, name)
		}
	}
	return names
}

// isSpec reports whether the issue is a spec: carrying the spec label among
// labels, or with sub-issues whatever its labels.
func (i issue) isSpec(labels Labels) bool {
	return i.labelled(labels.Spec) || i.hasChildren()
}

// hasChildren reports whether GitHub lists native sub-issues.
func (i issue) hasChildren() bool {
	return len(i.SubIssues.Nodes) > 0 || i.SubIssues.TotalCount > 0
}

// audience is who the issue is meant for, by labels. A nested spec is never
// a task for either, and an issue labelled for both is kept for the human.
func (i issue) audience(labels Labels) Audience {
	switch {
	case i.isSpec(labels):
		return Nobody
	case i.labelled(labels.Human):
		return Human
	case i.labelled(labels.Agent):
		return Agent
	}
	return Nobody
}

// repo returns the owner/name of the repo the issue is in, as its URL names
// it, or nothing when gh gave no URL.
func (i issue) repo() string {
	ref, err := ParseRef(i.URL)
	if err != nil {
		return ""
	}
	return ref.Repo
}

// ref returns the issue the node is, in the repo its URL names. A node gh
// gave no URL for is taken to be in the repo it was listed in.
func (n issueNode) ref() Ref {
	ref, err := ParseRef(n.URL)
	if err != nil {
		return Ref{Number: n.Number}
	}
	return ref
}

// localNumbers returns the numbers of the refs in repo, dropping the rest.
func localNumbers(refs []Ref, repo string) []int {
	var numbers []int
	for _, ref := range refs {
		if ref = ref.in(repo); ref.Repo == "" {
			numbers = append(numbers, ref.Number)
		}
	}
	return numbers
}

// isOpen reports whether a GitHub issue state is open.
func isOpen(state string) bool {
	return strings.EqualFold(state, "open")
}

// listedOrder orders children with those listed first, in listed order, then
// the rest as they came. A listed number that is not a child is dropped.
func listedOrder(listed, children []int) []int {
	ordered := make([]int, 0, len(children))
	for _, n := range listed {
		if slices.Contains(children, n) {
			ordered = append(ordered, n)
		}
	}
	for _, n := range children {
		if !slices.Contains(ordered, n) {
			ordered = append(ordered, n)
		}
	}
	return ordered
}
