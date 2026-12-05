package filewatch

import "crude/internal/metrics"

var (
	fileEvents = metrics.NewCounter(metrics.Meta{Name: "files.events", Group: metrics.GroupFiles, Title: "File system events",
		Help: "Project file changes observed by the watcher. Builds and installs produce bursts."})
	fileWatchStart = metrics.NewLatency(metrics.Meta{Name: "files.watch", Group: metrics.GroupFiles, Title: "Watcher setup",
		Help: "Walking the project to register directory watches.", Warn: 2_000_000, Crit: 10_000_000})
)
