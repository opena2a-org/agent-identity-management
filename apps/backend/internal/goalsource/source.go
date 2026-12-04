// Package goalsource says what a source of settings must answer so that a goal
// can be compared with it. It names no system. Each implementation lives in
// its own folder under this one and turns one kind of export into these
// answers.
package goalsource

// Accepted is one setting that lets agents of one kind use a resource.
type Accepted struct {
	// Kind is the agent kind the setting accepts.
	Kind string
	// Where says where the setting says so, in words a reader can follow back.
	Where string
}

// Pattern is one setting that accepts every kind whose name matches a
// pattern, so it also accepts kinds that do not exist yet.
type Pattern struct {
	// Pattern is the pattern as the setting writes it. "*" stands for any run
	// of characters.
	Pattern string
	// Where says where the setting says so.
	Where string
}

// Condition is one condition the source could not decide.
type Condition struct {
	// Text names the condition for the report.
	Text string
	// Kind is the kind the conditioned setting names. It is empty when the
	// setting names a pattern or no kind at all.
	Kind string
	// Where says where the setting says so.
	Where string
}

// Door is one entry that is not an agent kind and may also use a resource: a
// person, another system. Doors are shown and never judged.
type Door struct {
	// Name is the entry as the export writes it.
	Name string
	// Type says what the entry is, for example "person" or "system".
	Type string
	// Where says where the setting says so.
	Where string
}

// Refusal is the reason the export gives for not accepting a kind.
type Refusal struct {
	// Kind is the kind that is not accepted.
	Kind string
	// Reason is the reason in the export's own words.
	Reason string
}

// Unread is one source the export names that could not be read.
type Unread struct {
	// Source is the name the export gives the source.
	Source string
	// Reason says why it could not be read.
	Reason string
}

// Source is what the goal check asks of a set of exported settings. Every
// method answers from what was already read. None of them reads anything.
type Source interface {
	// Kinds lists every agent kind the export names.
	Kinds() []string
	// Resources lists every resource the export lists.
	Resources() []string
	// Accepts lists the kinds a resource accepts by name, with no open
	// condition.
	Accepts(resource string) []Accepted
	// Patterns lists the patterns a resource accepts, with no open condition.
	Patterns(resource string) []Pattern
	// Undecided lists the conditions on a resource that the source could not
	// decide.
	Undecided(resource string) []Condition
	// OtherDoors lists the entries that are not agent kinds and may also use
	// a resource.
	OtherDoors(resource string) []Door
	// Refusals lists the reasons the export gives for kinds a resource does
	// not accept.
	Refusals(resource string) []Refusal
	// SourcesNamed is the number of sources the export names, read or not.
	SourcesNamed() int
	// NotRead lists the sources the export names that could not be read.
	NotRead() []Unread
}
