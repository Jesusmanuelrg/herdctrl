package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
)

// tell shows each alert once as a notification of the system, across restarts.
func (s *server) tell(alerts []Alert) {
	if !s.notifies || len(alerts) == 0 {
		return
	}
	file := filepath.Join(s.home, toldFile)
	var told []string
	if data, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(data, &told)
	}
	before := len(told)
	for _, a := range alerts {
		if !slices.Contains(told, a.ID) {
			told = append(told, a.ID)
			go func() { _ = notify(clean(a.Title), clean(a.Body)) }()
		}
	}
	if len(told) > before {
		data, _ := json.Marshal(told[max(0, len(told)-500):])
		_ = writeFile(file, data)
	}
}
