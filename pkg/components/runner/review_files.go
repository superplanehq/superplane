package runner

import "embed"

// Ship trusted review code with the task. The pull request cannot supply the
// publisher or replace the provider sandbox.
//
//go:embed review/*.mjs
var reviewScripts embed.FS

func appendReviewScripts(files []TaskFile) ([]TaskFile, error) {
	entries, err := reviewScripts.ReadDir("review")
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		name := "review/" + entry.Name()
		content, err := reviewScripts.ReadFile(name)
		if err != nil {
			return nil, err
		}
		files = append(files, TaskFile{Path: name, Content: string(content), Mode: "0600"})
	}
	return files, nil
}
