package netclass

import "os"

// Detect classifies the link of the host. inContainer: the agent sees the
// container's network namespace, not the host's link, and cannot tell.
func Detect(inContainer bool) Verdict {
	if inContainer {
		return Unknown("running in a container")
	}
	return DetectFS(os.DirFS("/"))
}
