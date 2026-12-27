// Package config is the configuration point: an extension reads settings of
// its own the way the server reads its own. The extension declares one
// section, a prefix and a function that loads and validates. The server
// reads the environment for it; the extension reads neither the environment
// nor a file itself.
package config

import "time"

// Reader reads the variables under one prefix. A name is the variable's
// whole name, prefix included, such as "SAMPLE_BATCH_SIZE". An empty value
// reads as unset and gives the fallback.
//
// The reader refuses a name that is not under the section's prefix, and a
// number or a duration that does not parse: the read gives its fallback, and
// the server ends startup once LoadConfig has returned, naming the section
// and the variable. The reader works only during LoadConfig.
type Reader interface {
	String(name, fallback string) string
	Int(name string, fallback int) int
	Duration(name string, fallback time.Duration) time.Duration
}

// Section is implemented by an extension that has configuration.
//
// The prefix is upper-case letters and digits in words that each end in one
// underscore, such as "SAMPLE_". The server refuses at startup a prefix whose
// first word begins a variable of the server or of a library the server is
// built with, and a prefix that is, or lies under, the prefix of another
// extension; the line names both.
type Section interface {
	// ConfigPrefix is the prefix of every variable the section reads.
	ConfigPrefix() string
	// LoadConfig reads the section's variables through r, checks them and
	// keeps them. The server calls it once, before anything starts. An error
	// ends startup; one made with Invalid names the variable in the line.
	LoadConfig(r Reader) error
}

// KeyError says that one variable of a section holds a value the section
// refuses.
type KeyError struct {
	Key    string // the variable's whole name
	Reason string // what the value must be; never the value itself
}

func (e *KeyError) Error() string {
	return e.Key + ": " + e.Reason
}

// Invalid returns the error a section's LoadConfig returns for a variable
// whose value it refuses. key is the variable's whole name.
func Invalid(key, reason string) error {
	return &KeyError{Key: key, Reason: reason}
}
