package app

import (
	"net"
	"slices"
	"strings"
	"time"

	"crude/core/coreprotocol"
	"crude/internal/network"
)

func followsInterfaces(config coreprotocol.RemoteAccessConfig) bool {
	if !config.Enabled {
		return false
	}
	for _, choice := range network.ListenChoices(config.ListenAddress) {
		host, _, _ := net.SplitHostPort(choice)
		if strings.HasPrefix(host, "@") || config.PublicURL == "" && (host == "" || net.ParseIP(host).IsUnspecified()) {
			return true
		}
	}
	return false
}

// Changes of address need no settings write. Sample only for a dynamic bind;
// a Save that overlaps enumeration supersedes the sample, never the reverse.
func (h *coreRemote) watchInterfaces() {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-ticker.C:
			h.mu.Lock()
			config, generation := h.follow, h.generation
			h.mu.Unlock()
			if followsInterfaces(config) {
				h.refreshInterfaces(generation, network.RemoteInterfaces())
			}
		}
	}
}

func (h *coreRemote) refreshInterfaces(generation uint64, interfaces []network.RemoteInterface) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.ctx.Err() != nil || h.pending != nil || h.generation != generation || !followsInterfaces(h.follow) || slices.Equal(h.interfaces, interfaces) {
		return
	}
	h.interfaces = interfaces
	c, err := h.prepareLocked(h.follow, interfaces)
	if err == nil {
		err = c.commitLocked()
	}
	if err != nil {
		// An old IP may have moved to another network. Do not retain that bind.
		for _, e := range h.web {
			e.closeLocked()
		}
		h.web = nil
		if old := h.policy.Swap(nil); old != nil && old.release != nil {
			old.release()
		}
		h.access.Publish("", err)
	}
}
