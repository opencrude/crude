package coreprotocol

import "crude/workspace"

const (
	// GitPreviewShelf reviews selected working files.
	GitPreviewShelf = "git.preview_shelf"
	// GitCreateShelf saves a reviewed set and removes those changes from disk.
	GitCreateShelf = "git.create_shelf"
	// GitListShelves lists shelves belonging to the selected repository.
	GitListShelves = "git.list_shelves"
	// GitPreviewUnshelf checks a saved shelf against current disk files.
	GitPreviewUnshelf = "git.preview_unshelf"
	// GitRestoreShelf restores a reviewed shelf without consuming it.
	GitRestoreShelf = "git.restore_shelf"
)

// GitPreviewShelfRequest identifies exact working files in one repository.
type GitPreviewShelfRequest struct {
	RepositoryRoot string
	Paths          []string
}

// GitPreviewShelfResult carries the exact selected-set review.
type GitPreviewShelfResult struct{ Preview workspace.GitShelfPreview }

// GitCreateShelfRequest names the shelf and binds its reviewed preimages.
type GitCreateShelfRequest struct {
	RepositoryRoot string
	Name           string
	Preview        workspace.GitShelfPreview
}

// GitCreateShelfResult identifies the created shelf.
type GitCreateShelfResult struct{ ID string }

// GitListShelvesRequest selects a repository.
type GitListShelvesRequest struct{ RepositoryRoot string }

// GitListShelvesResult carries the selected repository's saved shelves.
type GitListShelvesResult struct{ Shelves []workspace.GitShelfSummary }

// GitPreviewUnshelfRequest selects a saved shelf in one repository.
type GitPreviewUnshelfRequest struct {
	RepositoryRoot string
	ID             string
}

// GitRestoreShelfRequest binds restore to reviewed files and content.
type GitRestoreShelfRequest struct {
	RepositoryRoot string
	Preview        workspace.GitShelfPreview
}

// GitRestoreShelfResult identifies the Local History safety copy.
type GitRestoreShelfResult struct{ SafetyID string }
