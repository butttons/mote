// Code generated from skills/mote by ./motex build; DO NOT EDIT.
//
// skills/mote/ at the repo root is the single source of truth for both
// `npx skills add butttons/mote` and `mote skill [topic]`.
// Run `./motex build` (or `./motex build --skip-web`) after editing skills/mote/.
package cli

import (
	"embed"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"

	"github.com/butttons/mote/apps/cli/internal/client"
)

//go:embed skilldocs/SKILL.md skilldocs/references/*.md
var skillDocsFS embed.FS

type skillTopic struct {
	name    string
	summary string
	file    string
}

func loadSkillTopics() ([]skillTopic, error) {
	entries, err := fs.ReadDir(skillDocsFS, "skilldocs/references")
	if err != nil {
		return nil, err
	}
	topics := make([]skillTopic, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		file := path.Join("skilldocs/references", entry.Name())
		data, err := skillDocsFS.ReadFile(file)
		if err != nil {
			return nil, err
		}
		name := strings.TrimSuffix(entry.Name(), ".md")
		topics = append(topics, skillTopic{
			name:    name,
			summary: summarizeSkillMarkdown(string(data)),
			file:    file,
		})
	}
	sort.Slice(topics, func(i, j int) bool {
		return topics[i].name < topics[j].name
	})
	return topics, nil
}

func summarizeSkillMarkdown(content string) string {
	var fallback string
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "# ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "# "))
		}
		if fallback == "" && !strings.HasPrefix(line, "#") {
			fallback = line
		}
	}
	return fallback
}

func normalizeSkillTopic(raw string) string {
	t := strings.TrimSpace(raw)
	t = strings.TrimPrefix(t, "./")
	t = strings.TrimPrefix(t, "references/")
	t = strings.TrimSuffix(t, ".md")
	return t
}

func formatSkillTopicList(topics []skillTopic) string {
	maxLen := 0
	for _, topic := range topics {
		if len(topic.name) > maxLen {
			maxLen = len(topic.name)
		}
	}
	var b strings.Builder
	for _, topic := range topics {
		if topic.summary != "" {
			fmt.Fprintf(&b, "  %-*s  %s\n", maxLen, topic.name, topic.summary)
		} else {
			fmt.Fprintf(&b, "  %s\n", topic.name)
		}
	}
	return b.String()
}

func skillHelpText() string {
	var b strings.Builder
	b.WriteString("Usage:\n")
	b.WriteString("  mote skill [topic | --list]\n\n")
	b.WriteString("Print the embedded Mote agent SKILL.md, list reference topics, or print a\n")
	b.WriteString("specific reference document (MCP clients should prefer mote://guide).\n")
	if topics, err := loadSkillTopics(); err == nil && len(topics) > 0 {
		b.WriteString("\nTopics:\n")
		b.WriteString(formatSkillTopicList(topics))
	}
	b.WriteString("\nExamples:\n")
	b.WriteString("  mote skill\n")
	b.WriteString("  mote skill --list\n")
	b.WriteString("  mote skill agent-loop\n")
	b.WriteString("  mote skill references/pr-replays.md\n")
	return b.String()
}

func runSkill(args ParsedArgs, stdout, stderr io.Writer) int {
	if args.boolFlag("list") || (len(args.Positionals) == 1 && args.Positionals[0] == "list") {
		topics, err := loadSkillTopics()
		if err != nil {
			return fail(stderr, "load embedded skill topics: %v", err)
		}
		fmt.Fprint(stdout, "Available skill reference topics:\n")
		fmt.Fprint(stdout, formatSkillTopicList(topics))
		fmt.Fprintln(stdout, "\nRun `mote skill <topic>` to print a reference document.")
		return client.ExitOK
	}

	if len(args.Positionals) > 1 {
		return fail(stderr, "expected at most one topic, got %d. Try: mote skill --help", len(args.Positionals))
	}

	if len(args.Positionals) == 0 {
		data, err := skillDocsFS.ReadFile("skilldocs/SKILL.md")
		if err != nil {
			return fail(stderr, "read embedded SKILL.md: %v", err)
		}
		content := string(data)
		fmt.Fprint(stdout, content)
		if !strings.HasSuffix(content, "\n") {
			fmt.Fprintln(stdout)
		}
		fmt.Fprintf(stdout, "\n---\nmote v%s · mote skill --list | mote skill <topic> | mote <cmd> --help\n", cliVersion)
		return client.ExitOK
	}

	rawTopic := args.Positionals[0]
	topicName := normalizeSkillTopic(rawTopic)
	topics, err := loadSkillTopics()
	if err != nil {
		return fail(stderr, "load embedded skill topics: %v", err)
	}
	for _, topic := range topics {
		if topic.name == topicName {
			data, err := skillDocsFS.ReadFile(topic.file)
			if err != nil {
				return fail(stderr, "read embedded skill topic %q: %v", topic.name, err)
			}
			content := string(data)
			fmt.Fprint(stdout, content)
			if !strings.HasSuffix(content, "\n") {
				fmt.Fprintln(stdout)
			}
			return client.ExitOK
		}
	}

	names := make([]string, 0, len(topics))
	for _, topic := range topics {
		names = append(names, topic.name)
	}
	return fail(stderr, "unknown skill topic %q. Valid topics: %s (run `mote skill --list` for descriptions)", rawTopic, strings.Join(names, ", "))
}
