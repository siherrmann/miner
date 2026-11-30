package cli

// Verb is the first word of a command line. The resource verbs are followed
// by a kind and its key (VERB KIND [KEY]); the direct verbs are workflow steps
// over the whole project and take their argument themselves (VERB [ARG]).
type Verb string

// The verbs, in the order of the help.
const (
	Create  Verb = "create"
	Update  Verb = "update"
	Delete  Verb = "delete"
	Get     Verb = "get"
	List    Verb = "list"
	Move    Verb = "move"
	Copy    Verb = "copy"
	Revert  Verb = "revert"
	Index   Verb = "index"
	Search  Verb = "search"
	Replace Verb = "replace"
)

// Verbs are all verbs in the order of the help.
var Verbs = []Verb{Create, Update, Delete, Get, List, Move, Copy, Revert, Index, Search, Replace}

// Group is a group of verbs in the help (a cobra group).
type Group struct {
	ID    string
	Title string
	Verbs []Verb
}

// Groups are the groups of the help, in their order: what every resource has,
// the verbs some resources have, and the workflow steps.
var Groups = []Group{
	{ID: "crud", Title: "Resources (VERB KIND [KEY]):", Verbs: []Verb{Create, Update, Delete, Get, List}},
	{ID: "verbs", Title: "Verbs of a resource (VERB KIND KEY):", Verbs: []Verb{Move, Copy, Revert}},
	{ID: "direct", Title: "Workflow steps (VERB [ARG]):", Verbs: []Verb{Index, Search, Replace}},
}

// verbInfo is what the help says of a verb and how a result without an
// object of its own reads.
type verbInfo struct {
	short string
	past  string
}

// verbs are the help line and the past tense of every verb.
var verbs = map[Verb]verbInfo{
	Create:  {"Create a resource", "created"},
	Update:  {"Change a resource", "updated"},
	Delete:  {"Delete a resource", "deleted"},
	Get:     {"Show one resource", "got"},
	List:    {"List resources", "listed"},
	Move:    {"Move a resource to another place", "moved"},
	Copy:    {"Copy a resource to another place", "copied"},
	Revert:  {"Take recorded changes back", "reverted"},
	Index:   {"Index a folder of the project: symbols, graph, retrieval and recall", "indexed"},
	Search:  {"Search the project: by meaning, in the code, for a file, by token rows", "searched"},
	Replace: {"Replace text across the project, every change recorded", "replaced"},
}

// Short is the line the help shows for v.
func (v Verb) Short() string { return verbs[v].short }

// Past is v in the past tense, as a result without an object reads
// ("deleted file a.go").
func (v Verb) Past() string { return verbs[v].past }

// Group is the ID of the help group of v, "" for a word that is no verb.
func (v Verb) Group() string {
	for _, g := range Groups {
		for _, w := range g.Verbs {
			if w == v {
				return g.ID
			}
		}
	}
	return ""
}

// Direct reports whether v is a workflow step that takes no kind.
func (v Verb) Direct() bool { return v.Group() == "direct" }
