package folderkind

import "path/filepath"

func personalDirectories(home string) ([]Place, error) {
	if home == "" {
		return nil, nil
	}
	var result []Place
	for _, name := range []string{"Desktop", "Documents", "Downloads", "Music", "Pictures", "Movies", "Public"} {
		result = append(result, Place{Name: name, Path: filepath.Join(home, name)})
	}
	return result, nil
}
