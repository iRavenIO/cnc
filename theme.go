package main

import (
	"os"
	"path/filepath"
	"regexp"

	"github.com/charmbracelet/lipgloss"
)

// Colours come from the current Omarchy theme, like amtui and whatscli.

type Theme struct {
	Accent, Fg, Muted, Dim, Sel, Bg, Red, Green, Yellow, Cyan string
}

func loadTheme() Theme {
	t := Theme{Accent: "#89b4fa", Fg: "#cdd6f4", Muted: "#585b70", Dim: "#6c7086", Sel: "#313244",
		Bg: "#1e1e2e", Red: "#f38ba8", Green: "#a6e3a1", Yellow: "#f9e2af", Cyan: "#94e2d5"}
	data, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".local/state/omarchy/current/theme/colors.toml"))
	if err != nil {
		return t
	}
	re := regexp.MustCompile(`(?m)^\s*(\w+)\s*=\s*"(#[0-9a-fA-F]{6})"`)
	for _, m := range re.FindAllStringSubmatch(string(data), -1) {
		switch m[1] {
		case "accent":
			t.Accent = m[2]
		case "foreground":
			t.Fg = m[2]
		case "muted":
			t.Muted = m[2]
		case "dark_foreground":
			t.Dim = m[2]
		case "lighter_background":
			t.Sel = m[2]
		case "background":
			t.Bg = m[2]
		case "red":
			t.Red = m[2]
		case "green":
			t.Green = m[2]
		case "yellow":
			t.Yellow = m[2]
		case "cyan":
			t.Cyan = m[2]
		}
	}
	return t
}

type styles struct {
	fg, dim, muted, accent, sel, bold, green, yellow, red, cyan lipgloss.Style
}

func newStyles(t Theme) styles {
	c := func(h string) lipgloss.Style { return lipgloss.NewStyle().Foreground(lipgloss.Color(h)) }
	return styles{
		fg: c(t.Fg), dim: c(t.Dim), muted: c(t.Muted), accent: c(t.Accent),
		sel:  lipgloss.NewStyle().Background(lipgloss.Color(t.Sel)).Foreground(lipgloss.Color(t.Fg)),
		bold: c(t.Fg).Bold(true), green: c(t.Green), yellow: c(t.Yellow), red: c(t.Red), cyan: c(t.Cyan),
	}
}
