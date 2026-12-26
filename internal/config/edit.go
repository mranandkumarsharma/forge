package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"gopkg.in/yaml.v3"
)

// AddExpectation appends e to the config file at path, creating the file
// with defaults if needed. Comments and formatting elsewhere are preserved.
// The result is validated before it replaces the file.
func AddExpectation(path string, e Expectation) error {
	return editExpectations(path, func(seq *yaml.Node) error {
		for _, item := range seq.Content {
			if field(item, "name") == e.Name {
				return fmt.Errorf("an expectation named %q already exists", e.Name)
			}
		}
		m := &yaml.Node{Kind: yaml.MappingNode, Style: yaml.FlowStyle}
		add := func(k, v string, tag string) {
			m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: k},
				&yaml.Node{Kind: yaml.ScalarNode, Value: v, Tag: tag})
		}
		add("name", e.Name, "!!str")
		add("port", strconv.Itoa(e.Port), "!!int")
		if e.Owner != "" {
			add("owner", e.Owner, "!!str")
		}
		if e.Project != "" {
			add("project", e.Project, "!!str")
		}
		if e.URL != "" {
			add("url", e.URL, "!!str")
		}
		seq.Content = append(seq.Content, m)
		seq.Style = 0 // block style list, one expectation per line
		return nil
	})
}

// SetExpectationURL sets (or, with "", clears) an expectation's health URL.
func SetExpectationURL(path, name, url string) error {
	return editExpectations(path, func(seq *yaml.Node) error {
		for _, item := range seq.Content {
			if field(item, "name") != name {
				continue
			}
			for i := 0; i+1 < len(item.Content); i += 2 {
				if item.Content[i].Value == "url" {
					if url == "" {
						item.Content = append(item.Content[:i], item.Content[i+2:]...)
					} else {
						item.Content[i+1].Value = url
					}
					return nil
				}
			}
			if url != "" {
				item.Content = append(item.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "url"},
					&yaml.Node{Kind: yaml.ScalarNode, Value: url, Tag: "!!str"})
			}
			return nil
		}
		return fmt.Errorf("no expectation named %q", name)
	})
}

// RemoveExpectation deletes the expectation with this name.
func RemoveExpectation(path, name string) error {
	return editExpectations(path, func(seq *yaml.Node) error {
		for i, item := range seq.Content {
			if field(item, "name") == name {
				seq.Content = append(seq.Content[:i], seq.Content[i+1:]...)
				return nil
			}
		}
		return fmt.Errorf("no expectation named %q", name)
	})
}

func field(m *yaml.Node, key string) string {
	if m.Kind != yaml.MappingNode {
		return ""
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1].Value
		}
	}
	return ""
}

var editing sync.Mutex // two edits at once would lose one of them

func editExpectations(path string, edit func(seq *yaml.Node) error) error {
	editing.Lock()
	defer editing.Unlock()
	// The file is replaced at the end; if it is a link, replace its target.
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		if err := WriteDefault(path); err != nil {
			return err
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("parsing %s: %w", path, err)
	}
	if doc.Kind == 0 { // empty file
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return fmt.Errorf("%s: top level is not a mapping", path)
	}
	var seq *yaml.Node
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "expectations" {
			seq = root.Content[i+1]
		}
	}
	if seq == nil {
		seq = &yaml.Node{Kind: yaml.SequenceNode}
		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "expectations"}, seq)
	}
	if seq.Kind != yaml.SequenceNode {
		if seq.Kind == yaml.ScalarNode && (seq.Value == "" || seq.Tag == "!!null") {
			*seq = yaml.Node{Kind: yaml.SequenceNode, HeadComment: seq.HeadComment, LineComment: seq.LineComment}
		} else {
			return fmt.Errorf("%s: expectations is not a list", path)
		}
	}
	if err := edit(seq); err != nil {
		return err
	}
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return err
	}
	// Validate before replacing: never leave a config Forge cannot load.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(out); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if _, err := Load(tmp.Name()); err != nil {
		return fmt.Errorf("refusing to write an invalid config: %w", err)
	}
	return os.Rename(tmp.Name(), path)
}
