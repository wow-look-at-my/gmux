// query.go writes the question that asks GitHub for the pull request of each
// checkout, and reads the answer.

package prs

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// PR is the pull request of a branch, as GitHub has it.
type PR struct {
	Number int
	Title  string
	URL    string
	// State is open, merged or closed.
	State string
	Draft bool
	// Checks is how the checks of the last commit stand: passed, failed or running. It is empty with no check.
	Checks string
	// Review is approved, changes or required. It is empty where no review decides anything.
	Review string
}

// The words of a PR's fields.
const (
	Open    = "open"
	Merged  = "merged"
	Closed  = "closed"
	Passed  = "passed"
	Failed  = "failed"
	Running = "running"
)

// fields is what the question reads of a pull request.
const fields = `fragment pr on PullRequest { number title url state isDraft reviewDecision ` +
	`headRepository { nameWithOwner } commits(last: 1) { nodes { commit { statusCheckRollup { state } } } } }`

// pulls is the pull requests of a branch, the newest first.
const pulls = `pullRequests(headRefName: $b%d, first: 5, orderBy: {field: CREATED_AT, direction: DESC}) { nodes { ...pr } }`

// question is the GraphQL query for some checkouts, with its variables. A checkout that is a fork has its pull
// request in the repository it came from, so that one is asked too.
func question(wanted []Checkout) (query string, vars map[string]string) {
	var decl, body []string
	vars = map[string]string{}
	for i, c := range wanted {
		n := strconv.Itoa(i)
		owner, name, _ := strings.Cut(c.Repo, "/")
		vars["o"+n], vars["n"+n], vars["b"+n] = owner, name, c.Branch
		decl = append(decl, "$o"+n+": String!, $n"+n+": String!, $b"+n+": String!")
		mine := fmt.Sprintf(pulls, i)
		body = append(body, "r"+n+": repository(owner: $o"+n+", name: $n"+n+") { "+mine+" parent { "+mine+" } }")
	}
	return "query(" + strings.Join(decl, ", ") + ") { " + strings.Join(body, " ") + " } " + fields, vars
}

// node is a pull request as the answer writes it.
type node struct {
	Number         int
	Title          string
	URL            string
	State          string
	IsDraft        bool
	ReviewDecision string
	HeadRepository struct{ NameWithOwner string }
	Commits        struct {
		Nodes []struct {
			Commit struct {
				StatusCheckRollup *struct{ State string }
			}
		}
	}
}

// list is the pull requests of one branch in one repository.
type list struct {
	PullRequests struct{ Nodes []node }
}

// answer reads GitHub's answer to a question. A checkout with no pull request is not in the result. ok is false
// for an answer that holds no data at all.
func answer(data []byte, wanted []Checkout) (found map[Checkout]PR, ok bool) {
	var reply struct {
		Data map[string]*struct {
			list
			Parent *list
		}
	}
	if err := json.Unmarshal(data, &reply); err != nil || reply.Data == nil {
		return nil, false
	}
	found = map[Checkout]PR{}
	for i, c := range wanted {
		repo := reply.Data["r"+strconv.Itoa(i)]
		if repo == nil {
			continue
		}
		nodes := repo.PullRequests.Nodes
		if repo.Parent != nil {
			nodes = append(nodes, repo.Parent.PullRequests.Nodes...)
		}
		if n, ok := pick(nodes, c.Repo); ok {
			found[c] = n.pr()
		}
	}
	return found, true
}

// pick is the pull request of a branch of a repository: an open one first, then the newest. A pull request whose
// branch is in another repository is another branch with the same name.
func pick(nodes []node, repo string) (node, bool) {
	var best *node
	for i := range nodes {
		n := &nodes[i]
		if !strings.EqualFold(n.HeadRepository.NameWithOwner, repo) {
			continue
		}
		if best == nil || (n.State == "OPEN" && best.State != "OPEN") {
			best = n
		}
	}
	if best == nil {
		return node{}, false
	}
	return *best, true
}

// pr puts a pull request in this package's own words.
func (n node) pr() PR {
	pr := PR{Number: n.Number, Title: n.Title, URL: n.URL, State: strings.ToLower(n.State), Draft: n.IsDraft}
	switch n.ReviewDecision {
	case "APPROVED":
		pr.Review = "approved"
	case "CHANGES_REQUESTED":
		pr.Review = "changes"
	case "REVIEW_REQUIRED":
		pr.Review = "required"
	}
	if len(n.Commits.Nodes) > 0 && n.Commits.Nodes[0].Commit.StatusCheckRollup != nil {
		switch n.Commits.Nodes[0].Commit.StatusCheckRollup.State {
		case "SUCCESS":
			pr.Checks = Passed
		case "FAILURE", "ERROR":
			pr.Checks = Failed
		case "PENDING", "EXPECTED":
			pr.Checks = Running
		}
	}
	return pr
}
