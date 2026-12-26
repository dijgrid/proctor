// Package app holds the names the tool goes by, so that renaming the command
// means changing Command here and the directory cmd/proctor.
package app

const (
	// Command is what people and agents type.
	Command = "proctor"
	// Product names files, directories, notes and git config keys.
	Product = "proctor"
	// Branch is the branch the gate protects.
	Branch = "main"
	// ChecksFile is the check definition, relative to the repository root.
	ChecksFile = ".proctor/checks"
	// HomeEnv overrides the directory that holds the gates.
	HomeEnv = "PROCTOR_HOME"
)

// Version is set at release time with -ldflags "-X ...".
var Version = "dev"
