package coreclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"time"

	"crude/core/coreprotocol"
)

// UploadReference streams already-sized, SHA-256 identified content. Invoke on
// a background command; creation metadata contains no bytes, replacement uses
// only the original download digest and exact reference revision.
func (c *Client) UploadReference(ctx context.Context, workspaceID string, in coreprotocol.ReferenceUploadCommand, source io.Reader) (coreprotocol.ReferenceView, error) {
	return c.uploadReference(ctx, workspaceID, in, source, nil)
}

func (c *Client) uploadReference(ctx context.Context, workspaceID string, in coreprotocol.ReferenceUploadCommand, source io.Reader, progress func(int64, int64)) (coreprotocol.ReferenceView, error) {
	var out coreprotocol.ReferenceView
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	id, err := c.stageUpload(ctx, workspaceID, in, source, progress)
	if err != nil {
		return out, err
	}
	// Do not abort on a lost final acknowledgement. CallWith retains this exact
	// commit ID across carrier replacement and exposes it on UncertainError.
	_, err = c.CallWith(ctx, workspaceID, coreprotocol.ReferenceUploadCommit, &coreprotocol.ReferenceUploadCommand{SessionID: in.SessionID, UploadID: id}, &out, CallOptions{ID: randomID()})
	return out, err
}

func (c *Client) stageUpload(ctx context.Context, workspaceID string, in coreprotocol.ReferenceUploadCommand, source io.Reader, progress func(int64, int64)) (string, error) {
	if in.Size < 0 || in.Size > coreprotocol.ReferenceMaxBytes || source == nil {
		return "", errors.New("invalid upload source")
	}
	metadata, err := coreprotocol.Marshal(&in)
	if err != nil {
		return "", err
	}
	s, reader, err := c.openBulk(ctx, workspaceID, coreprotocol.ReferenceUploadBegin, coreprotocol.BulkStart{Size: in.Size, Digest: in.Digest, Metadata: metadata})
	if err != nil {
		return "", err
	}
	defer s.Close()
	stop := context.AfterFunc(ctx, func() { _ = s.Close() })
	defer stop()
	body, err := reader.Next()
	if err != nil {
		return "", err
	}
	var ready coreprotocol.BulkReady
	if err = coreprotocol.Decode(body, &ready); err != nil {
		return "", err
	}
	if ready.Fault != nil {
		_ = sendValues(s, &coreprotocol.TopicAck{})
		return "", ready.Fault
	}
	var begun coreprotocol.ReferenceUploadResult
	if err = coreprotocol.Decode(ready.Metadata, &begun); err != nil {
		return "", err
	}
	if begun.UploadID == "" || ready.Size != in.Size {
		return "", errors.New("invalid upload admission")
	}
	seq, err := sendBulkSource(s, source, in.Size, in.Digest, progress)
	if err != nil {
		return "", err
	}
	body, err = reader.Next()
	if err != nil {
		return "", err
	}
	var final coreprotocol.BulkHeader
	if err = coreprotocol.Decode(body, &final); err != nil {
		return "", err
	}
	if final.Fault != nil {
		_ = sendValues(s, &coreprotocol.TopicAck{})
		return "", final.Fault
	}
	if !final.Final || final.Seq != seq || final.Offset != in.Size || final.Digest != in.Digest {
		return "", errors.New("invalid upload completion")
	}
	_ = sendValues(s, &coreprotocol.TopicAck{Seq: seq})
	_ = s.CloseWrite()
	_, _ = reader.Next()
	return begun.UploadID, nil
}

// ImportFile sends only a basename, destination and verified bytes. The local
// source is never interpreted on the destination machine. This operation is
// deliberately create-only; a collision is not permission to replace a file.
func (v *WorkspaceView) ImportFile(ctx context.Context, directory, name, source string, data []byte, progress func(int64, int64)) (string, error) {
	if (source == "") == (data == nil) {
		return "", errors.New("choose exactly one file source")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var reader io.Reader
	in := coreprotocol.ReferenceUploadCommand{Purpose: coreprotocol.WorkspaceUpload}
	if source != "" {
		file, size, digest, err := openUploadSource(ctx, source)
		if err != nil {
			return "", err
		}
		defer func() { _ = file.Close() }()
		reader, in.Size, in.Digest = file, size, digest
	} else {
		if len(data) > coreprotocol.ReferenceMaxBytes {
			return "", errors.New("choose a file of at most 64 MiB")
		}
		digest := sha256.Sum256(data)
		reader, in.Size, in.Digest = bytes.NewReader(data), int64(len(data)), hex.EncodeToString(digest[:])
	}
	if progress != nil {
		progress(0, in.Size)
	}
	id, err := v.Client.stageUpload(ctx, v.ID, in, reader, progress)
	if err != nil {
		return "", err
	}
	var out coreprotocol.FileOperationResult
	_, err = v.Client.CallWith(ctx, v.ID, coreprotocol.FilesImport, &coreprotocol.FileImportRequest{Directory: directory, Name: name, UploadID: id, Digest: in.Digest}, &out, CallOptions{ID: randomID()})
	return out.NewPath, err
}
