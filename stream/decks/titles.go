package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
)

// Titles of web videos, looked up when they're queued because mpv only learns one once it plays the
// entry. They're kept in the deck's own mpv, under user-data, so they go when it quits.

// fetchTitles looks up each web video's title in turn. A failed lookup is only reported: the video is
// queued all the same, and status falls back to its URL.
func fetchTitles(ctx context.Context, deck string, videos []string) error {
	for _, video := range videos {
		if _, err := fetchTitle(ctx, deck, video); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			fmt.Fprintf(os.Stderr, "no title for %s: %v\n", video, err)
		}
	}
	return nil
}

// fetchTitle looks up a web video's title and stores it on the deck. It's "" for a file.
func fetchTitle(ctx context.Context, deck, video string) (string, error) {
	if !strings.HasPrefix(video, "http://") && !strings.HasPrefix(video, "https://") {
		return "", nil
	}
	// One entry is enough to name a whole playlist, which mpv queues as a single entry until it plays.
	// --no-playlist matches mpv, which plays just the video of a link that names both.
	lookup := exec.CommandContext(ctx, "yt-dlp", "--no-playlist", "--flat-playlist", "--playlist-items", "1",
		"--print", "%(playlist_title,title)s", "--", video)
	lookup.Stderr = os.Stderr
	out, err := lookup.Output()
	if err != nil {
		return "", fmt.Errorf("yt-dlp: %w", err)
	}
	title := strings.TrimSpace(string(out))
	return title, set(deck, "user-data/decks/titles/"+titleKey(video), title)
}

// storedTitles maps titleKey(video) to its title.
func storedTitles(deck string) (map[string]string, error) {
	// Read from the top: mpv fails on a path under user-data that nothing has set yet.
	data, err := get[struct {
		Decks struct {
			Titles map[string]string `json:"titles"`
		} `json:"decks"`
	}](deck, "user-data")
	return data.Decks.Titles, err
}

// titleKey escapes a URL's slashes, which mpv would take as levels of user-data.
func titleKey(video string) string { return url.PathEscape(video) }
