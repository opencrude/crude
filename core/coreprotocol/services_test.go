package coreprotocol

import "testing"

func TestRemoteAccessWatchIsNotSlowCoreWork(t *testing.T) {
	if !RemoteBound(RemoteAccessWatch) {
		t.Error("waiting for a pairing change must not count as slow core work")
	}
	for _, method := range []string{RemoteAccessRead, RemotePairingOpen, RemotePairingClose, RemotePairingDecide, RemoteDeviceRevoke} {
		if RemoteBound(method) {
			t.Errorf("%s must still report slow local work", method)
		}
	}
}

// Requests that wait for a model or a remote server are timed apart from
// local work; sending a prompt and reading Git state stay local requests.
func TestRemoteBoundSeparatesModelAndRemoteWork(t *testing.T) {
	for _, method := range []string{AgentCompact, GitCommitMessage, GitExplain, GitFetch, GitPull, GitPush, GitLFS, HistoryRefresh, AccountPlanUsage, AccountModels} {
		if !RemoteBound(method) {
			t.Errorf("%s waits for a model or a remote server", method)
		}
	}
	for _, method := range []string{SubmitInput, SteerInput, GitSnapshot, GitCommitModel, GitCommitStaged, Attach} {
		if RemoteBound(method) {
			t.Errorf("%s is local work", method)
		}
	}
}
