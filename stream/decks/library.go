package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// libraryFolders are where the page may queue local videos from. start_studio sets them.
var libraryFolders = filepath.SplitList(os.Getenv("DECKS_VIDEOS"))

var errNotInLibrary = errors.New("that isn't a video in the configured folders")

type library struct {
	Folders    []libraryFolder `json:"folders"`
	Unreadable []string        `json:"unreadable"` // folders missing or not mounted
}

type libraryFolder struct {
	Path   string   `json:"path"`
	Videos []string `json:"videos"` // relative to Path
}

func readLibrary() library {
	found := library{Folders: []libraryFolder{}, Unreadable: []string{}}
	for _, folder := range libraryFolders {
		videos, root, err := findVideos(folder)
		if err != nil {
			found.Unreadable = append(found.Unreadable, folder)
			continue
		}
		found.Folders = append(found.Folders, libraryFolder{root, videos})
	}
	return found
}

func findVideos(folder string) (videos []string, root string, err error) {
	root, err = filepath.EvalSymlinks(folder) // WalkDir doesn't follow a root that's a link
	if err != nil {
		return nil, "", err
	}
	videos = []string{}
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if path == root {
				return err
			}
			return nil // one bad folder inside doesn't hide the rest
		}
		if entry.Type().IsRegular() && isVideo(path) {
			inside, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			videos = append(videos, inside)
		}
		return nil
	})
	return videos, root, err
}

// libraryVideo returns path with its links followed, if that's still a video in the library.
func libraryVideo(path string) (string, error) {
	path, err := filepath.EvalSymlinks(path)
	if err != nil || !filepath.IsAbs(path) || !isVideo(path) {
		return "", errNotInLibrary
	}
	for _, folder := range libraryFolders {
		root, err := filepath.EvalSymlinks(folder)
		if err != nil {
			continue
		}
		if inside, err := filepath.Rel(root, path); err == nil && filepath.IsLocal(inside) {
			return path, nil
		}
	}
	return "", errNotInLibrary
}

// isVideo goes by the same extensions as stream.
func isVideo(path string) bool {
	return slices.Contains([]string{".mkv", ".mp4", ".avi", ".webm"}, strings.ToLower(filepath.Ext(path)))
}
