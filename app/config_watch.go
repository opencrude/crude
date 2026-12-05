package app

import "crude/app/internal/configfile"

// The core reloads the committed config; shells get its published settings.
func watchFileConfig(loaded func(FileConfig)) (func(), error) {
	path := ConfigPath()
	return configfile.Watch(path, func() {
		cfg, err := loadFileConfigFrom(path)
		if err == nil && loaded != nil {
			loaded(cfg)
		}
	})
}
