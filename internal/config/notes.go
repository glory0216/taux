package config

import (
	"encoding/json"
	"os"
	"path/filepath"
)

const notesFileName = "notes.json"

// LoadNotes reads the notes map from configDir/notes.json.
// Returns an empty map if the file does not exist.
func LoadNotes(configDir string) map[string]string {
	path := filepath.Join(configDir, notesFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		return make(map[string]string)
	}
	m := make(map[string]string)
	if err := json.Unmarshal(data, &m); err != nil {
		return make(map[string]string)
	}
	return m
}

// SaveNotes writes the notes map to configDir/notes.json.
func SaveNotes(configDir string, notesMap map[string]string) error {
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(notesMap, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(configDir, notesFileName), data, 0o644)
}

// GetNote returns the note for a session ID, or empty string if none.
func GetNote(notesMap map[string]string, sessionID string) string {
	return notesMap[sessionID]
}
