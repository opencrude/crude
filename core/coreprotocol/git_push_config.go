package coreprotocol

import (
	"crude/workspace/gitrepo"
)

const (
	// GitPreviewRemoteTagDelete reads one tag at the configured push destination.
	GitPreviewRemoteTagDelete = "git.preview_remote_tag_delete"
	// GitDeleteRemoteTag applies a reviewed remote tag lease.
	GitDeleteRemoteTag = "git.delete_remote_tag"
	// GitPreviewPushURL previews an independent push URL change.
	GitPreviewPushURL = "git.preview_push_url"
	// GitSetPushURLReviewed saves the reviewed independent push URL.
	GitSetPushURLReviewed = "git.set_push_url_reviewed"
	// GitPreviewTagPush reads the exact local tag object and push destination.
	GitPreviewTagPush = "git.preview_tag_push"
	// GitPushTagReviewed pushes the reviewed tag without force.
	GitPushTagReviewed = "git.push_tag_reviewed"
)

// GitPreviewPushURLRequest selects the remote and its proposed push URL.
type GitPreviewPushURLRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
	Remote         string `json:"remote"`
	URL            string `json:"url"`
}

// GitPreviewPushURLResult contains the push URL review evidence.
type GitPreviewPushURLResult struct {
	Preview gitrepo.PushURLPreview `json:"preview"`
}

// GitSetPushURLReviewedRequest binds the push URL change to its preview.
type GitSetPushURLReviewedRequest struct {
	RepositoryRoot string                 `json:"repository_root,omitempty"`
	Preview        gitrepo.PushURLPreview `json:"preview"`
}

// GitPreviewTagPushRequest selects one named remote and tag.
type GitPreviewTagPushRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
	Remote         string `json:"remote"`
	Tag            string `json:"tag"`
}

// GitPreviewTagPushResult contains the tag push review evidence.
type GitPreviewTagPushResult struct {
	Preview gitrepo.TagPushPreview `json:"preview"`
}

// GitPushTagReviewedRequest binds one exact tag push to its preview.
type GitPushTagReviewedRequest struct {
	RepositoryRoot string                 `json:"repository_root,omitempty"`
	Preview        gitrepo.TagPushPreview `json:"preview"`
}

// GitRemoteTagDeleteResult carries the exact object at the remote destination.
type GitRemoteTagDeleteResult struct {
	Preview gitrepo.RemoteTagDeletion `json:"preview"`
}

// GitDeleteRemoteTagRequest names the reviewed worktree and remote object.
type GitDeleteRemoteTagRequest struct {
	RepositoryRoot string                    `json:"repository_root,omitempty"`
	Preview        gitrepo.RemoteTagDeletion `json:"preview"`
}
