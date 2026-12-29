package agentproto

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The calls about issues, agent.issue.* (docs/specs/tasks.md 9.3). A device
// answers for the issues whose home it is; whoever shows the issues of several
// devices asks each of them.

// MaxIssuePage is how much one answer carries, well below what one message
// between two devices may hold.
const MaxIssuePage = 512 << 10

// IssueListInput asks for the summaries after the one with the ID After.
type IssueListInput struct {
	After string `json:"after,omitempty"`
}

// IssueListOutput is a page of summaries by ID. More says that others follow.
type IssueListOutput struct {
	Issues []IssueSummary `json:"issues"`
	More   bool           `json:"more,omitempty"`
}

// IssueGetInput asks for an issue. Before leaves out what stands in its
// timeline from that record on, for reading further back.
type IssueGetInput struct {
	ID     string `json:"id"`
	Before int64  `json:"before,omitempty"`
}

// IssueCreateInput makes an issue. Change is an ID the sender makes up, under
// which the issue is made once however often this arrives.
type IssueCreateInput struct {
	Change string `json:"change"`
	// By is the agent on another device that makes it; none is the user.
	By   *IssueAuthor `json:"by,omitempty"`
	Open IssueOpen    `json:"open"`
	// Records, such as links, are stored with it.
	Records []IssueRecord `json:"records,omitempty"`
}

// IssueChangeInput adds records to an issue, all of them or none. Only their
// kind and body count; the home fills in the rest.
type IssueChangeInput struct {
	ID     string `json:"id"`
	Change string `json:"change"`
	// By is the agent on another device that changes it; none is the user.
	By      *IssueAuthor  `json:"by,omitempty"`
	Records []IssueRecord `json:"records"`
}

// IssueOutput is an issue as it stands after the call. When it has another home
// now, MovedTo names it, nothing was changed here, and the call belongs there.
type IssueOutput struct {
	Issue Issue `json:"issue"`
}

// IssueSearchInput asks for the issues that fit everything that is set. Deleted
// ones and the pointers of moved ones never do.
type IssueSearchInput struct {
	// Text holds words that all stand in the number, the title, the
	// description, or the comments.
	Text string `json:"text,omitempty"`
	// Number is the one it has on this device.
	Number int64 `json:"number,omitempty"`
	// Address is a web address it links, such as a request's.
	Address string `json:"address,omitempty"`
	// Resource is what it links.
	Resource *Resource `json:"resource,omitempty"`
	// Repo is the address of its project's repository.
	Repo string `json:"repo,omitempty"`
	// ClosedSinceMs leaves out what was closed before, and OpenOnly all that
	// is closed.
	ClosedSinceMs int64 `json:"closed_since_ms,omitempty"`
	OpenOnly      bool  `json:"open_only,omitempty"`
	Limit         int   `json:"limit,omitempty"`
}

// IssueFound is one issue a search found. Text is the line that holds the words
// when the title does not.
type IssueFound struct {
	IssueSummary
	Text string `json:"text,omitempty"`
}

// IssueSearchOutput lists what a search found, the last changed first. More
// says that some were left out.
type IssueSearchOutput struct {
	Found []IssueFound `json:"found"`
	More  bool         `json:"more,omitempty"`
}

// Page keeps the first ones that fit in an answer of at most limit bytes.
func (o IssueSearchOutput) Page(limit int) IssueSearchOutput {
	for i, f := range o.Found {
		b, _ := json.Marshal(f)
		if limit -= len(b) + 1; limit < 0 && i > 0 {
			o.Found, o.More = o.Found[:i], true
			break
		}
	}
	return o
}

// IssueNumberInput asks for the number an issue would get on this device. Take
// keeps that number for it.
type IssueNumberInput struct {
	ID   string `json:"id"`
	Take bool   `json:"take,omitempty"`
}

// IssueNumberOutput is that number.
type IssueNumberOutput struct {
	Number int64 `json:"number"`
}

// IssueMoveInput gives an issue another home.
type IssueMoveInput struct {
	ID     string `json:"id"`
	Change string `json:"change"`
	// To is the ID of the device it moves to.
	To string `json:"to"`
}

// IssueRecordsInput asks for the records of an issue after a sequence.
type IssueRecordsInput struct {
	ID    string `json:"id"`
	After int64  `json:"after,omitempty"`
}

// IssueRecordsOutput is a page of records. More says that others follow.
type IssueRecordsOutput struct {
	Records []IssueRecord `json:"records"`
	More    bool          `json:"more,omitempty"`
}

// IssueFileInput asks for a part of an issue's file.
type IssueFileInput struct {
	ID     string `json:"id"`
	Path   string `json:"path"`
	Offset int64  `json:"offset,omitempty"`
}

// IssueFileOutput is that part. The file is Size bytes long.
type IssueFileOutput struct {
	Data []byte `json:"data"`
	Size int64  `json:"size"`
}

// IssueFileAddInput adds a file to an issue in parts, one after another. Key
// names the upload and is made up by the sender.
type IssueFileAddInput struct {
	ID     string `json:"id"`
	Key    string `json:"key"`
	Name   string `json:"name"`
	Offset int64  `json:"offset,omitempty"`
	Data   []byte `json:"data"`
	// Last ends the upload.
	Last bool `json:"last,omitempty"`
}

// IssueFileAddOutput is the file, once its last part arrived.
type IssueFileAddOutput struct {
	File *IssueFile `json:"file,omitempty"`
}

// IssueResolveInput asks what a text names that an issue can link: an address, a
// chat's ID, a commit, a path, or another issue.
type IssueResolveInput struct {
	Text string `json:"text"`
	// Kind is the kind of resource when the text alone does not tell.
	Kind string `json:"kind,omitempty"`
	// Project is where #12, a commit, a branch, or a path is looked up, and Dir
	// the folder of it to look in, such as a chat's worktree.
	Project *IssueProject `json:"project,omitempty"`
	Dir     string        `json:"dir,omitempty"`
	// Here has the device answer from what it knows itself.
	Here bool `json:"here,omitempty"`
}

// IssueResolveOutput is that resource, as a link without a relation. Note says
// why its state is not known, such as a missing sign-in.
type IssueResolveOutput struct {
	Link ResourceLink `json:"link"`
	Note string       `json:"note,omitempty"`
}

// IssueOffersInput asks what a project has of a kind that a task can link: its
// last commits, or its files.
type IssueOffersInput struct {
	Project *IssueProject `json:"project"`
	Kind    string        `json:"kind"`
	// Text holds words that the commit or the path has.
	Text string `json:"text,omitempty"`
}

// IssueOffersOutput are those things as links.
type IssueOffersOutput struct {
	Links []ResourceLink `json:"links,omitempty"`
}

// IssueRequestsInput asks for the pull or merge requests of a branch, by the
// address of its repository.
type IssueRequestsInput struct {
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
}

// IssueRequestsOutput are those requests as links, the newest first.
type IssueRequestsOutput struct {
	Links []ResourceLink `json:"links,omitempty"`
}

// IssueArrival tells a device that an issue has its home there now. It reads
// the records and the files from the old one.
type IssueArrival struct {
	ID string `json:"id"`
}

// Page keeps what fits in an answer of at most limit bytes: the newest part of
// the timeline from before on, with its comments, and the whole rest. Earlier
// is then the record to ask further back from.
func (is Issue) Page(before int64, limit int) Issue {
	size := func(v any) int {
		b, _ := json.Marshal(v)
		return len(b) + 1
	}
	comments, timeline := is.Comments, is.Timeline
	is.Comments, is.Timeline, is.Earlier = nil, nil, 0
	byID := map[string]IssueCommentView{}
	for _, c := range comments {
		byID[c.ID] = c
	}
	left := limit - size(is)
	for i := len(timeline) - 1; i >= 0; i-- {
		e := timeline[i]
		if before > 0 && e.Seq >= before {
			continue
		}
		cost := size(e)
		c, has := byID[e.Comment]
		if has {
			cost += size(c)
		}
		if left -= cost; left < 0 && len(is.Timeline) > 0 {
			// Records of one change to the text stand on several lines.
			is.Earlier = is.Timeline[len(is.Timeline)-1].Seq
			break
		}
		is.Timeline = append(is.Timeline, e)
		if has {
			is.Comments = append(is.Comments, c)
		}
	}
	slices.Reverse(is.Timeline)
	slices.Reverse(is.Comments)
	return is
}

// TaskName is what a person reads for a task: its number and the name of its
// device, T-128 · dev-remote.
func TaskName(number int64, device string) string {
	return "T-" + strconv.FormatInt(number, 10) + " · " + device
}

var taskNameRE = regexp.MustCompile(`^(?i:T)-([1-9]\d{0,8})[ \x{a0}]?·[ \x{a0}]?(\S(?:.*\S)?)$`)

// TaskNameCanFollow reports whether the name of a task can begin after a text:
// not within a longer name, a path, or a file. A "#" that begins a word calls a
// task, and one within a word is the mark of a place in a page.
func TaskNameCanFollow(before string) bool {
	word, called := strings.CutSuffix(before, "#")
	if word == "" {
		return true
	}
	last, _ := utf8.DecodeLastRuneInString(word)
	if strings.ContainsRune(`-_/.\#`, last) {
		return false
	}
	return !called || last >= 0x2E80 || !unicode.IsLetter(last) && !unicode.IsDigit(last)
}

// ParseTaskName reads such a name, when it is all of text.
func ParseTaskName(text string) (number int64, device string, ok bool) {
	m := taskNameRE.FindStringSubmatch(text)
	if m == nil {
		return 0, "", false
	}
	number, err := strconv.ParseInt(m[1], 10, 64)
	return number, m[2], err == nil
}
