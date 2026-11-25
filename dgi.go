package yotto

import (
	_ "embed"
	"strings"
)

// DOCKER_GIT_INFO is written by _data/dgi.sh (make dgi) before every build.
//
//go:embed DOCKER_GIT_INFO
var fileDockerGitInfo string

var (
	CommitHash string
	CommitTime string
	BranchName string
	Version    string
	RemoteURL  string
)

func init() {
	for _, line := range strings.Split(fileDockerGitInfo, "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch k {
		case "HASH":
			CommitHash = v
		case "COMMITTIME":
			CommitTime = v
		case "BRANCH":
			BranchName = v
		case "VERSION":
			Version = v
		case "REMOTE":
			RemoteURL = v
		}
	}
}

func ShortCommit() string {
	if len(CommitHash) > 8 {
		return CommitHash[:8]
	}
	return CommitHash
}
