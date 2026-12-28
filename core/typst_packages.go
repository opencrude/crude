package core

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"crude/internal/network"
	"crude/internal/typstpkg"
)

// The core owns outbound policy. Never send source, file paths or arbitrary
// URLs, and do not follow even a same-host redirect to a different resource.
func readTypstPackage(ctx context.Context, spec string) ([]byte, error) {
	name, ok := typstpkg.ArchiveName(spec)
	if !ok {
		return nil, errors.New("invalid Typst package name or version")
	}
	client := network.RouteOf(ctx).Client(15 * time.Second)
	defer client.CloseIdleConnections()
	return downloadTypstArchive(ctx, client, name)
}

func downloadTypstArchive(ctx context.Context, client *http.Client, name string) ([]byte, error) {
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://packages.typst.org/preview/"+name, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("cannot reach Typst Universe")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength > typstpkg.MaxArchive {
		return nil, errors.New("the Typst package is unavailable or too large")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, typstpkg.MaxArchive+1))
	if err != nil || len(data) > typstpkg.MaxArchive {
		return nil, errors.New("cannot read Typst package")
	}
	return data, nil
}
