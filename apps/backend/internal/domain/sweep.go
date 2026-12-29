package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// The form of a sweep: what one machine may send about the agents and tool
// servers found on it. It is row 1 of the build order in
// docs/design/unregistered-agents.md, and it is the same form as
// apps/backend/contracts/sweep.schema.json; TestSweepSchemaFileAndTypesSayTheSameThing
// holds the two together.
//
// Nothing here reads a clock, a network, a file or a store. No route takes a
// sweep yet and no table keeps one.

// SweepSchemaVersion is the version of the form. A change of the form is a
// new number (section 5.4).
const SweepSchemaVersion = 1

// The bounds the page states (sections 3.3 and 5.1).
const (
	MaxSweepPayloadBytes   = 64 * 1024 // a payload is at most 64 KB
	MaxSweepFound          = 200       // and holds at most 200 found things
	MaxSweepMachineLabel   = 64        // a label is at most 64 characters
	MaxSweepEntryName      = 64        // an entry name is at most 64 characters
	MinSweepProcessCount   = 1         // a process count is from 1
	MaxSweepProcessCount   = 9         // to 9
	MaxSweepTookMs         = 5000      // a sweep ends at 5 seconds
	SweepDigestHexDigits   = 64        // a digest has 64 digits
	MaxSweepPackageName    = 214       // as mcp_servers.package_name (migration 152)
	MaxSweepListWord       = 64        // an id from one of the tool's fixed lists
	MaxSweepVersion        = 64        // a version text
	MaxSweepServerHost     = 259       // a host name of 253, a colon and a port
	MaxSweepStartedAtChars = 40        // one time, as RFC 3339 writes it
)

// SweepKind is the kind of a found thing.
type SweepKind string

const (
	SweepKindAgentProgram     SweepKind = "agent-program"
	SweepKindAgentIdentity    SweepKind = "agent-identity"
	SweepKindToolServer       SweepKind = "tool-server"
	SweepKindLocalModel       SweepKind = "local-model"
	SweepKindAIConfigFile     SweepKind = "ai-configuration-file"
	SweepKindFrameworkPackage SweepKind = "framework-package"
)

// SweepKinds is the closed set of kinds.
var SweepKinds = []SweepKind{
	SweepKindAgentProgram,
	SweepKindAgentIdentity,
	SweepKindToolServer,
	SweepKindLocalModel,
	SweepKindAIConfigFile,
	SweepKindFrameworkPackage,
}

// SweepSystemFamily is the kind of operating system, with no version and no
// build.
type SweepSystemFamily string

const (
	SweepSystemLinux   SweepSystemFamily = "linux"
	SweepSystemMacOS   SweepSystemFamily = "macos"
	SweepSystemWindows SweepSystemFamily = "windows"
)

// SweepSystemFamilies is the closed set of system families.
var SweepSystemFamilies = []SweepSystemFamily{SweepSystemLinux, SweepSystemMacOS, SweepSystemWindows}

// SweepTransport is how a tool server is reached.
type SweepTransport string

const (
	SweepTransportStdio SweepTransport = "stdio"
	SweepTransportSSE   SweepTransport = "sse"
	SweepTransportHTTP  SweepTransport = "http"
)

// SweepTransports is the closed set of transports.
var SweepTransports = []SweepTransport{SweepTransportStdio, SweepTransportSSE, SweepTransportHTTP}

// SweepScope says whether a start folder was read.
type SweepScope string

const (
	SweepScopeHome        SweepScope = "home"
	SweepScopeStartFolder SweepScope = "start-folder"
)

// SweepScopes is the closed set of scopes.
var SweepScopes = []SweepScope{SweepScopeHome, SweepScopeStartFolder}

// Sweep is one payload, field by field as section 5.1 gives it.
type Sweep struct {
	Schema       int               `json:"schema"`
	SweepID      string            `json:"sweepId"`
	MachineID    string            `json:"machineId"`
	MachineLabel string            `json:"machineLabel"`
	SystemFamily SweepSystemFamily `json:"systemFamily"`
	ToolVersion  string            `json:"toolVersion"`
	ListVersion  int               `json:"listVersion"`
	StartedAt    time.Time         `json:"startedAt"`
	TookMs       int               `json:"tookMs"`
	Scope        SweepScope        `json:"scope"`
	Partial      bool              `json:"partial"`
	Skipped      SweepSkipped      `json:"skipped"`
	Found        []SweepFinding    `json:"found"`
}

// SweepSkipped counts what a sweep did not send, by reason. EntryName counts
// the tool servers whose entry name was left out because it did not hold the
// form of an entry name; the check holds it equal to the number of tool
// servers in Found that carry no entry name.
type SweepSkipped struct {
	TooLarge   int `json:"tooLarge"`
	Unreadable int `json:"unreadable"`
	TimeLimit  int `json:"timeLimit"`
	OverCount  int `json:"overCount"`
	EntryName  int `json:"entryName,omitempty"`
}

// SweepFinding is one found thing. A field its kind does not carry is empty.
type SweepFinding struct {
	Kind             SweepKind      `json:"kind"`
	KnownName        string         `json:"knownName,omitempty"`
	EntryName        string         `json:"entryName,omitempty"`
	Place            string         `json:"place"`
	FolderDigest     string         `json:"folderDigest,omitempty"`
	Package          *SweepPackage  `json:"package,omitempty"`
	RemoteHostDigest string         `json:"remoteHostDigest,omitempty"`
	Transport        SweepTransport `json:"transport,omitempty"`
	AgentID          string         `json:"agentId,omitempty"`
	PublicKeyDigest  string         `json:"publicKeyDigest,omitempty"`
	ServerHost       string         `json:"serverHost,omitempty"`
	ProcessCount     int            `json:"processCount,omitempty"`
}

// SweepPackage is the package a tool server runs, or a framework package.
type SweepPackage struct {
	Ecosystem string `json:"ecosystem"`
	Name      string `json:"name"`
	Version   string `json:"version,omitempty"`
}

// SweepWhole is the field name of a refusal that is about the payload as a
// whole and not about one field of it.
const SweepWhole = "sweep"

// SweepRefusal names the field that was refused and says why.
type SweepRefusal struct {
	Field  string
	Reason string
}

func (r *SweepRefusal) Error() string {
	return fmt.Sprintf("sweep refused: %s %s", r.Field, r.Reason)
}

// The fields of each object of the form, and the ones that must be there.
var (
	sweepFields = []string{
		"schema", "sweepId", "machineId", "machineLabel", "systemFamily", "toolVersion",
		"listVersion", "startedAt", "tookMs", "scope", "partial", "skipped", "found",
	}
	sweepRequiredFields = sweepFields

	sweepSkippedFields         = []string{"tooLarge", "unreadable", "timeLimit", "overCount", "entryName"}
	sweepSkippedRequiredFields = []string{"tooLarge", "unreadable", "timeLimit", "overCount"}

	sweepPackageFields         = []string{"ecosystem", "name", "version"}
	sweepPackageRequiredFields = []string{"ecosystem", "name"}

	sweepFindingRequiredFields = []string{"kind", "place"}
)

// sweepFindingFields says which fields a found thing of each kind may carry.
// A program carries nothing of an identity and an identity nothing of a
// program: nothing in a sweep ties the two (section 6.3, rule 3).
var sweepFindingFields = map[SweepKind][]string{
	SweepKindAgentProgram:     {"kind", "knownName", "place", "processCount"},
	SweepKindLocalModel:       {"kind", "knownName", "place", "processCount"},
	SweepKindAgentIdentity:    {"kind", "place", "folderDigest", "agentId", "publicKeyDigest", "serverHost"},
	SweepKindToolServer:       {"kind", "entryName", "place", "folderDigest", "package", "remoteHostDigest", "transport"},
	SweepKindAIConfigFile:     {"kind", "knownName", "place", "folderDigest"},
	SweepKindFrameworkPackage: {"kind", "knownName", "place", "package"},
}

// sweepTextRule bounds one text: its length in characters and the characters
// it may hold.
type sweepTextRule struct {
	min     int
	max     int
	pattern string // empty: any character
	holds   string // the pattern in words, for the refusal
	re      *regexp.Regexp
}

func newSweepTextRule(min, max int, pattern, holds string) sweepTextRule {
	rule := sweepTextRule{min: min, max: max, pattern: pattern, holds: holds}
	if pattern != "" {
		rule.re = regexp.MustCompile(pattern)
	}
	return rule
}

var (
	// A random id, written as a UUID in lower case.
	sweepRuleRandomID = newSweepTextRule(36, 36,
		`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`,
		"a random id of 32 lower case hex digits in five groups")
	// The label a developer typed. Empty by default.
	sweepRuleMachineLabel = newSweepTextRule(0, MaxSweepMachineLabel, "", "")
	// The name of a tool server's configuration entry.
	sweepRuleEntryName = newSweepTextRule(1, MaxSweepEntryName, `^[A-Za-z0-9._@/-]+$`,
		"letters, digits, dots, dashes, underscores, at signs and slashes")
	// A package's name, in the same characters as an entry name.
	sweepRulePackageName = newSweepTextRule(1, MaxSweepPackageName, `^[A-Za-z0-9._@/-]+$`,
		"letters, digits, dots, dashes, underscores, at signs and slashes")
	// A word from one of the tool's fixed lists: a known name, a place, an
	// ecosystem. An agent id is held to the same characters.
	sweepRuleListWord = newSweepTextRule(1, MaxSweepListWord, `^[A-Za-z0-9._-]+$`,
		"letters, digits, dots, dashes and underscores")
	// A version of the tool or of a package.
	sweepRuleVersion = newSweepTextRule(1, MaxSweepVersion, `^[A-Za-z0-9._+-]+$`,
		"letters, digits, dots, dashes, underscores and plus signs")
	// A digest: the word sha256, a colon and 64 lower case hex digits.
	sweepRuleDigest = newSweepTextRule(len("sha256:")+SweepDigestHexDigits, len("sha256:")+SweepDigestHexDigits,
		`^sha256:[0-9a-f]{64}$`, "the word sha256, a colon and 64 lower case hex digits")
	// A host name, with a port or without. No path.
	sweepRuleServerHost = newSweepTextRule(1, MaxSweepServerHost, `^[A-Za-z0-9.-]+(:[0-9]{1,5})?$`,
		"a host name, with a port or without")
	// One time as RFC 3339 writes it. The check also parses it.
	sweepRuleStartedAt = newSweepTextRule(1, MaxSweepStartedAtChars, "", "")
)

// A text that holds one of these holds a path under a home folder, or a word
// that stands for one. The text is tested as sweepPlainPath writes it.
var sweepHomePathForms = []*regexp.Regexp{
	regexp.MustCompile(`/(users|home)/[^/]`),                  // /Users/<name>, /home/<name>, C:\Users\<name>
	regexp.MustCompile(`/documents and settings/[^/]`),        // the older form of the same
	regexp.MustCompile(`(^|[^a-z0-9._/-])/root(/|$)`),         // the home folder of root
	regexp.MustCompile(`(^|[^a-z0-9._-])~[a-z0-9._-]*/`),      // ~/x and ~name/x
	regexp.MustCompile(`^~[a-z0-9._-]*$`),                     // ~ and ~name alone
	regexp.MustCompile(`\$home|\$\{home\}|\$env:userprofile`), // a variable that names it
	regexp.MustCompile(`%userprofile%|%homepath%`),
}

// A separator, and after it any run of separators and of segments that are
// one dot. Whoever opens a path reads all of it as one separator: /home//name
// and /home/./name are the folder /home/name.
var sweepIdleSeparators = regexp.MustCompile(`/(\.?/)+`)

// sweepPlainPath writes a text the one way the home path forms are tested
// against: in lower case, with every backslash read as a slash, and with
// every run of separators read as one. A path is then refused however its
// separators were written.
func sweepPlainPath(text string) string {
	plain := strings.ToLower(strings.ReplaceAll(text, `\`, "/"))
	return sweepIdleSeparators.ReplaceAllString(plain, "/")
}

// sweepHoldsHomePath says whether a text holds a path under a home folder.
func sweepHoldsHomePath(text string) bool {
	plain := sweepPlainPath(text)
	for _, form := range sweepHomePathForms {
		if form.MatchString(plain) {
			return true
		}
	}
	return false
}

// CheckSweep is the one check of the form. It takes a sweep as the bytes a
// machine would send and answers either with the sweep, which then holds the
// form, or with the field that is refused and why.
//
// It refuses a field the form does not name, a fixed word outside its set, a
// text over its bound or with a character outside its set, a text that holds
// a path under a home folder, and a count that does not agree with what the
// sweep holds. It reads nothing but its argument.
func CheckSweep(payload []byte) (*Sweep, *SweepRefusal) {
	if len(payload) > MaxSweepPayloadBytes {
		return nil, &SweepRefusal{SweepWhole, fmt.Sprintf("is larger than %d bytes", MaxSweepPayloadBytes)}
	}
	root, refusal := parseSweepPayload(payload)
	if refusal != nil {
		return nil, refusal
	}

	c := &sweepChecker{}
	sweep := c.sweep(root)
	if c.refusal != nil {
		return nil, c.refusal
	}
	return sweep, nil
}

// sweepChecker keeps the first refusal it meets. Every later one is dropped,
// so a caller hears of one field at a time, in the order of the form.
type sweepChecker struct {
	refusal *SweepRefusal
}

func (c *sweepChecker) refuse(field, reason string) {
	if c.refusal == nil {
		c.refusal = &SweepRefusal{Field: field, Reason: reason}
	}
}

func (c *sweepChecker) sweep(root *sweepNode) *Sweep {
	fields := c.object(root, "", sweepFields, sweepRequiredFields)
	if c.refusal != nil {
		return nil
	}

	sweep := &Sweep{}
	sweep.Schema = c.whole(fields, "", "schema", SweepSchemaVersion, SweepSchemaVersion)
	sweep.SweepID = c.text(fields, "", "sweepId", sweepRuleRandomID)
	sweep.MachineID = c.text(fields, "", "machineId", sweepRuleRandomID)
	sweep.MachineLabel = c.text(fields, "", "machineLabel", sweepRuleMachineLabel)
	sweep.SystemFamily = SweepSystemFamily(c.word(fields, "", "systemFamily", sweepWords(SweepSystemFamilies)))
	sweep.ToolVersion = c.text(fields, "", "toolVersion", sweepRuleVersion)
	sweep.ListVersion = c.whole(fields, "", "listVersion", 1, -1)
	startedAt := c.text(fields, "", "startedAt", sweepRuleStartedAt)
	if c.refusal == nil {
		at, err := time.Parse(time.RFC3339, startedAt)
		if err != nil {
			c.refuse("startedAt", "is not a time as RFC 3339 writes it")
		}
		sweep.StartedAt = at
	}
	sweep.TookMs = c.whole(fields, "", "tookMs", 0, MaxSweepTookMs)
	sweep.Scope = SweepScope(c.word(fields, "", "scope", sweepWords(SweepScopes)))
	sweep.Partial = c.flag(fields, "", "partial")

	skipped := c.object(fields["skipped"], "skipped", sweepSkippedFields, sweepSkippedRequiredFields)
	sweep.Skipped = SweepSkipped{
		TooLarge:   c.whole(skipped, "skipped", "tooLarge", 0, -1),
		Unreadable: c.whole(skipped, "skipped", "unreadable", 0, -1),
		TimeLimit:  c.whole(skipped, "skipped", "timeLimit", 0, -1),
		OverCount:  c.whole(skipped, "skipped", "overCount", 0, -1),
		EntryName:  c.whole(skipped, "skipped", "entryName", 0, -1),
	}

	found := fields["found"]
	if c.refusal == nil && found.kind != sweepNodeList {
		c.refuse("found", "is not a list")
	}
	if c.refusal == nil && len(found.items) > MaxSweepFound {
		c.refuse("found", fmt.Sprintf("holds more than %d things", MaxSweepFound))
	}
	if c.refusal != nil {
		return nil
	}
	sweep.Found = make([]SweepFinding, 0, len(found.items))
	for i, item := range found.items {
		sweep.Found = append(sweep.Found, c.finding(item, fmt.Sprintf("found[%d]", i)))
		if c.refusal != nil {
			return nil
		}
	}

	c.heldTogether(sweep)
	if c.refusal != nil {
		return nil
	}
	return sweep
}

func (c *sweepChecker) finding(node *sweepNode, path string) SweepFinding {
	finding := SweepFinding{}
	if node.kind != sweepNodeObject {
		c.refuse(path, "is not an object")
		return finding
	}
	// The kind is read first: it says which fields the thing may carry.
	if _, ok := node.named["kind"]; !ok {
		c.refuse(path+".kind", "is missing")
		return finding
	}
	finding.Kind = SweepKind(c.word(node.named, path, "kind", sweepWords(SweepKinds)))
	if c.refusal != nil {
		return finding
	}
	fields := c.object(node, path, sweepFindingFields[finding.Kind], sweepFindingRequiredFields)
	if c.refusal != nil {
		return finding
	}

	finding.KnownName = c.text(fields, path, "knownName", sweepRuleListWord)
	finding.EntryName = c.text(fields, path, "entryName", sweepRuleEntryName)
	finding.Place = c.text(fields, path, "place", sweepRuleListWord)
	finding.FolderDigest = c.text(fields, path, "folderDigest", sweepRuleDigest)
	if pkg, ok := fields["package"]; ok {
		pkgPath := path + ".package"
		pkgFields := c.object(pkg, pkgPath, sweepPackageFields, sweepPackageRequiredFields)
		finding.Package = &SweepPackage{
			Ecosystem: c.text(pkgFields, pkgPath, "ecosystem", sweepRuleListWord),
			Name:      c.text(pkgFields, pkgPath, "name", sweepRulePackageName),
			Version:   c.text(pkgFields, pkgPath, "version", sweepRuleVersion),
		}
	}
	finding.RemoteHostDigest = c.text(fields, path, "remoteHostDigest", sweepRuleDigest)
	finding.Transport = SweepTransport(c.word(fields, path, "transport", sweepWords(SweepTransports)))
	finding.AgentID = c.text(fields, path, "agentId", sweepRuleListWord)
	finding.PublicKeyDigest = c.text(fields, path, "publicKeyDigest", sweepRuleDigest)
	finding.ServerHost = c.text(fields, path, "serverHost", sweepRuleServerHost)
	finding.ProcessCount = c.whole(fields, path, "processCount", MinSweepProcessCount, MaxSweepProcessCount)
	return finding
}

// heldTogether checks what one field says against another.
func (c *sweepChecker) heldTogether(sweep *Sweep) {
	// An entry name that does not hold its form is left out and counted
	// (section 5.1): the count and the tool servers with no entry name agree.
	withoutEntryName := 0
	for i, finding := range sweep.Found {
		if finding.Kind == SweepKindToolServer && finding.EntryName == "" {
			withoutEntryName++
		}
		// A folder digest is for a thing found in a start folder.
		if finding.FolderDigest != "" && sweep.Scope != SweepScopeStartFolder {
			c.refuse(fmt.Sprintf("found[%d].folderDigest", i),
				fmt.Sprintf("is for a thing found in a start folder, and the scope is %q", sweep.Scope))
		}
	}
	if sweep.Skipped.EntryName != withoutEntryName {
		c.refuse("skipped.entryName", fmt.Sprintf(
			"counts %d entry names left out, and %d tool servers carry no entry name",
			sweep.Skipped.EntryName, withoutEntryName))
	}
	// A sweep that a bound stopped is marked partial (section 3.3).
	if !sweep.Partial && sweep.Skipped.TimeLimit > 0 {
		c.refuse("partial", "is false, and skipped.timeLimit says the time limit stopped the sweep")
	}
	if !sweep.Partial && sweep.Skipped.OverCount > 0 {
		c.refuse("partial", "is false, and skipped.overCount says things were counted and not sent")
	}
}

// object reads a node as an object of the form. It refuses a field that is
// not named, in the order the payload gives them, then a named field that
// must be there and is not.
func (c *sweepChecker) object(node *sweepNode, path string, named, required []string) map[string]*sweepNode {
	if c.refusal != nil {
		return nil
	}
	if node == nil || node.kind != sweepNodeObject {
		if path == "" {
			path = SweepWhole
		}
		c.refuse(path, "is not an object")
		return nil
	}
	for _, key := range node.keys {
		if !sweepHasWord(named, key) {
			c.refuse(sweepFieldPath(path, key), "is not a field of the form")
			return nil
		}
	}
	for _, key := range required {
		if _, ok := node.named[key]; !ok {
			c.refuse(sweepFieldPath(path, key), "is missing")
			return nil
		}
	}
	return node.named
}

// text reads a text field. A field that is not there reads as empty; object
// has already refused one that must be there.
func (c *sweepChecker) text(fields map[string]*sweepNode, path, name string, rule sweepTextRule) string {
	node, ok := fields[name]
	if c.refusal != nil || !ok {
		return ""
	}
	field := sweepFieldPath(path, name)
	if node.kind != sweepNodeText {
		c.refuse(field, "is not a text")
		return ""
	}
	if sweepHoldsHomePath(node.text) {
		c.refuse(field, "holds a path under a home folder")
		return ""
	}
	length := utf8.RuneCountInString(node.text)
	switch {
	case length > rule.max:
		c.refuse(field, fmt.Sprintf("is longer than %d characters", rule.max))
	case length < rule.min && length == 0:
		c.refuse(field, "is empty")
	case length < rule.min:
		c.refuse(field, fmt.Sprintf("is shorter than %d characters", rule.min))
	case rule.re != nil && !rule.re.MatchString(node.text):
		c.refuse(field, "is not "+rule.holds)
	}
	if c.refusal != nil {
		return ""
	}
	return node.text
}

// word reads a field that holds one word of a closed set.
func (c *sweepChecker) word(fields map[string]*sweepNode, path, name string, set []string) string {
	node, ok := fields[name]
	if c.refusal != nil || !ok {
		return ""
	}
	field := sweepFieldPath(path, name)
	if node.kind != sweepNodeText {
		c.refuse(field, "is not a text")
		return ""
	}
	if sweepHoldsHomePath(node.text) {
		c.refuse(field, "holds a path under a home folder")
		return ""
	}
	if !sweepHasWord(set, node.text) {
		c.refuse(field, "is not one of "+strings.Join(set, ", "))
		return ""
	}
	return node.text
}

// whole reads a whole number from min to max. A max below zero is no upper
// bound but the one of the type.
func (c *sweepChecker) whole(fields map[string]*sweepNode, path, name string, min, max int) int {
	node, ok := fields[name]
	if c.refusal != nil || !ok {
		return 0
	}
	field := sweepFieldPath(path, name)
	if node.kind != sweepNodeNumber || !sweepWholeNumber.MatchString(node.text) {
		c.refuse(field, "is not a whole number")
		return 0
	}
	value, err := strconv.Atoi(node.text)
	switch {
	case err != nil:
		c.refuse(field, "is not a whole number the form can hold")
	case min == max && value != min:
		c.refuse(field, fmt.Sprintf("is not %d", min))
	case value < min:
		c.refuse(field, fmt.Sprintf("is less than %d", min))
	case max >= 0 && value > max:
		c.refuse(field, fmt.Sprintf("is more than %d", max))
	}
	if c.refusal != nil {
		return 0
	}
	return value
}

func (c *sweepChecker) flag(fields map[string]*sweepNode, path, name string) bool {
	node, ok := fields[name]
	if c.refusal != nil || !ok {
		return false
	}
	if node.kind != sweepNodeFlag {
		c.refuse(sweepFieldPath(path, name), "is not true or false")
		return false
	}
	return node.flag
}

var sweepWholeNumber = regexp.MustCompile(`^-?(0|[1-9][0-9]*)$`)

func sweepFieldPath(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

func sweepHasWord(set []string, word string) bool {
	for _, each := range set {
		if each == word {
			return true
		}
	}
	return false
}

func sweepWords[T ~string](set []T) []string {
	words := make([]string, 0, len(set))
	for _, each := range set {
		words = append(words, string(each))
	}
	return words
}

// sweepNode is one value of a payload as it was written, with the fields of
// an object in their order. The check reads this and not a typed value, so
// that a field outside the form is seen and named, and a field given twice
// is refused where a typed read would keep one of the two in silence.
type sweepNode struct {
	kind  sweepNodeKind
	text  string // a text, or a number as written
	flag  bool
	keys  []string
	named map[string]*sweepNode
	items []*sweepNode
}

type sweepNodeKind int

const (
	sweepNodeNull sweepNodeKind = iota
	sweepNodeObject
	sweepNodeList
	sweepNodeText
	sweepNodeNumber
	sweepNodeFlag
	// An object or a list nested deeper than the form goes. Nothing of it
	// was kept, and no field of the form holds one.
	sweepNodeTooDeep
)

// sweepFormDepth is how deep the form nests: the sweep, its list of found
// things, one found thing, and that thing's package. An object or a list
// below that is no value of the form: the reading passes over it and keeps
// nothing of it.
const sweepFormDepth = 4

// sweepStep is one step from a value of a payload to a value inside it: to a
// field by its name, or to a place in a list.
type sweepStep struct {
	key    string
	index  int
	inList bool
}

// sweepReader reads a payload into nodes. It keeps the steps from the payload
// to the value it is reading, never more than sweepFormDepth of them, and
// writes them as the name of a field only when it refuses. It calls itself
// no deeper than the form nests. So what a reading holds grows with the size
// of the payload and with nothing else, however the payload nests.
type sweepReader struct {
	dec   *json.Decoder
	steps []sweepStep
}

func parseSweepPayload(payload []byte) (*sweepNode, *SweepRefusal) {
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.UseNumber()
	reader := &sweepReader{dec: dec, steps: make([]sweepStep, 0, sweepFormDepth)}
	root, refusal := reader.node()
	if refusal != nil {
		return nil, refusal
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, &SweepRefusal{SweepWhole, "holds more than one JSON value"}
	}
	return root, nil
}

// field writes the steps to the value being read as the name of its field,
// the same way the check names one.
func (r *sweepReader) field() string {
	var name strings.Builder
	for i, step := range r.steps {
		switch {
		case step.inList:
			name.WriteString("[" + strconv.Itoa(step.index) + "]")
		case i == 0:
			name.WriteString(step.key)
		default:
			name.WriteString("." + step.key)
		}
	}
	return name.String()
}

// node reads the next value of the payload. It goes no deeper than the form
// does: an object or a list below sweepFormDepth is passed over and handed
// on as a value too deep for the form, which the check then refuses by the
// name of its field, as it refuses any value that is not what the field
// holds.
func (r *sweepReader) node() (*sweepNode, *SweepRefusal) {
	notJSON := &SweepRefusal{SweepWhole, "is not valid JSON"}
	tok, err := r.dec.Token()
	if err != nil {
		return nil, notJSON
	}
	switch value := tok.(type) {
	case json.Delim:
		if value != '{' && value != '[' {
			return nil, notJSON
		}
		if len(r.steps) >= sweepFormDepth {
			if !r.passOver() {
				return nil, notJSON
			}
			return &sweepNode{kind: sweepNodeTooDeep}, nil
		}
		if value == '{' {
			node := &sweepNode{kind: sweepNodeObject, named: map[string]*sweepNode{}}
			for r.dec.More() {
				keyTok, err := r.dec.Token()
				if err != nil {
					return nil, notJSON
				}
				key, ok := keyTok.(string)
				if !ok {
					return nil, notJSON
				}
				r.steps = append(r.steps, sweepStep{key: key})
				if _, twice := node.named[key]; twice {
					return nil, &SweepRefusal{r.field(), "is given twice"}
				}
				child, refusal := r.node()
				if refusal != nil {
					return nil, refusal
				}
				r.steps = r.steps[:len(r.steps)-1]
				node.keys = append(node.keys, key)
				node.named[key] = child
			}
			if _, err := r.dec.Token(); err != nil {
				return nil, notJSON
			}
			return node, nil
		}
		node := &sweepNode{kind: sweepNodeList}
		for r.dec.More() {
			r.steps = append(r.steps, sweepStep{index: len(node.items), inList: true})
			child, refusal := r.node()
			if refusal != nil {
				return nil, refusal
			}
			r.steps = r.steps[:len(r.steps)-1]
			node.items = append(node.items, child)
		}
		if _, err := r.dec.Token(); err != nil {
			return nil, notJSON
		}
		return node, nil
	case string:
		return &sweepNode{kind: sweepNodeText, text: value}, nil
	case json.Number:
		return &sweepNode{kind: sweepNodeNumber, text: value.String()}, nil
	case bool:
		return &sweepNode{kind: sweepNodeFlag, flag: value}, nil
	}
	return &sweepNode{kind: sweepNodeNull}, nil
}

// passOver reads to the end of the object or list that was just opened, and
// keeps nothing of it but how many of them are open. It is one loop: it does
// not call itself, however deep the payload nests. It answers false when
// what it read is not valid JSON.
func (r *sweepReader) passOver() bool {
	for open := 1; open > 0; {
		tok, err := r.dec.Token()
		if err != nil {
			return false
		}
		if delim, ok := tok.(json.Delim); ok {
			if delim == '{' || delim == '[' {
				open++
			} else {
				open--
			}
		}
	}
	return true
}
