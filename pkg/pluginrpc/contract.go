// Package pluginrpc defines the wire constraints shared by plugin manifests,
// the daemon and runner companions. Neither side needs the other's runtime.
package pluginrpc

import (
	"regexp"
	"strings"
)

// MaxBytes includes the envelope at each transport boundary.
const MaxBytes = 1 << 20

// RunnerConcurrency bounds simultaneous calls from one service request, not
// the number of calls it can make over its lifetime.
const RunnerConcurrency = 4

var (
	methodName  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,127}$`)
	extensionID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*@[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*$`)
)

func ValidMethod(name string) bool {
	return methodName.MatchString(name) && !strings.HasPrefix(name, "rpc.")
}

func ValidExtension(id string) bool { return extensionID.MatchString(id) }
