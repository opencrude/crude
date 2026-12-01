package coreprotocol

import "crude/workspace"

const (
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
	Preview workspace.GitPushURLPreview `json:"preview"`
}

// GitSetPushURLReviewedRequest binds the push URL change to its preview.
type GitSetPushURLReviewedRequest struct {
	RepositoryRoot string                      `json:"repository_root,omitempty"`
	Preview        workspace.GitPushURLPreview `json:"preview"`
}

// GitPreviewTagPushRequest selects one named remote and local tag.
type GitPreviewTagPushRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
	Remote         string `json:"remote"`
	Tag            string `json:"tag"`
}

// GitPreviewTagPushResult contains the tag push review evidence.
type GitPreviewTagPushResult struct {
	Preview workspace.GitTagPushPreview `json:"preview"`
}

// GitPushTagReviewedRequest binds one exact tag push to its preview.
type GitPushTagReviewedRequest struct {
	RepositoryRoot string                      `json:"repository_root,omitempty"`
	Preview        workspace.GitTagPushPreview `json:"preview"`
}
