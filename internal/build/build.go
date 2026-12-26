// Package build carries the identity of the source a binary was built from.
package build

// Revision is set with -ldflags. It is a git commit, or a digest of the
// working tree when the tree is dirty or is not a repository.
var Revision = "unknown"
