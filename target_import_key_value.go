package gateway

import (
	"bufio"
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// Parse data only: do not apply shell expansion, comments, or unquoted escapes to credentials.
func keyValueFields(line string) (map[string]string, error) {
	chars := []rune(line)
	fields := map[string]string{}
	invalid := func() (map[string]string, error) { return nil, fmt.Errorf("invalid key-value fields") }
	for i := 0; i < len(chars); {
		for i < len(chars) && unicode.IsSpace(chars[i]) {
			i++
		}
		if i == len(chars) {
			break
		}
		start := i
		for i < len(chars) && chars[i] != '=' && !unicode.IsSpace(chars[i]) {
			i++
		}
		key := strings.ToLower(string(chars[start:i]))
		for i < len(chars) && unicode.IsSpace(chars[i]) {
			i++
		}
		if key == "" || i == len(chars) || chars[i] != '=' {
			return invalid()
		}
		i++
		separated := i < len(chars) && unicode.IsSpace(chars[i])
		for i < len(chars) && unicode.IsSpace(chars[i]) {
			i++
		}
		// An empty assignment must not swallow the next field as a credential.
		empty := false
		if separated {
			next := i
			for next < len(chars) && chars[next] != '=' && !unicode.IsSpace(chars[next]) {
				next++
			}
			if next < len(chars) && chars[next] == '=' {
				switch strings.ToLower(string(chars[i:next])) {
				case "host", "port", "user", "authtype", "auth_type", "password", "target_password", "title", "name", "slug", "group":
					empty = true
				}
			}
		}
		var value strings.Builder
		if !empty && i < len(chars) && (chars[i] == '\'' || chars[i] == '"') {
			quote := chars[i]
			i++
			closed := false
			for i < len(chars) {
				c := chars[i]
				i++
				if c == quote {
					closed = true
					break
				}
				if c == '\\' && i < len(chars) && (chars[i] == quote || chars[i] == '\\') {
					c = chars[i]
					i++
				}
				value.WriteRune(c)
			}
			if !closed || i < len(chars) && !unicode.IsSpace(chars[i]) {
				return invalid()
			}
		} else if !empty {
			for i < len(chars) && !unicode.IsSpace(chars[i]) {
				value.WriteRune(chars[i])
				i++
			}
		}
		switch key {
		case "title":
			key = "name"
		case "authtype":
			key = "auth_type"
		case "password":
			key = "target_password"
		case "host", "port", "user", "name", "auth_type", "target_password", "slug", "group":
		default:
			return invalid()
		}
		if _, exists := fields[key]; exists || strings.ContainsRune(value.String(), 0) {
			return invalid()
		}
		fields[key] = value.String()
	}
	return fields, nil
}

func detectImportFormat(content string) string {
	trimmed := strings.TrimSpace(content)
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		return "json"
	}
	for _, line := range strings.Split(trimmed, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if fields, err := keyValueFields(line); err == nil && len(fields) > 1 {
			return "key_value"
		}
		// A compact assignment followed by more tokens is not an SSH config directive.
		words := strings.Fields(line)
		if len(words) > 1 && strings.Contains(words[0], "=") {
			for _, word := range words[1:] {
				key, _, assignment := strings.Cut(word, "=")
				if assignment {
					switch strings.ToLower(key) {
					case "host", "port", "user", "authtype", "auth_type", "password", "target_password", "title", "name", "slug", "group":
						return "key_value"
					}
				}
			}
		}
		break
	}
	return "ssh_config"
}

func parseKeyValueImport(content string) ([]ImportRow, error) {
	rows := []ImportRow{}
	scanner := bufio.NewScanner(strings.NewReader(content))
	scanner.Buffer(make([]byte, 4096), 1<<20)
	lineNumber := 0
	for scanner.Scan() {
		lineNumber++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields, err := keyValueFields(line)
		if err != nil {
			return nil, fmt.Errorf("第 %d 行键值配置无效", lineNumber)
		}
		input := PutInput{Target: Target{Port: 22, Enabled: true, AuthType: "password", SourceMode: "private", AllowedSources: []string{"127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"}, Tags: []string{}}}
		input.Host, input.User, input.Name, input.TargetPassword = fields["host"], fields["user"], fields["name"], fields["target_password"]
		input.Slug = fields["slug"]
		input.Group = fields["group"]
		if input.Name == "" {
			input.Name = input.Host
		}
		if port, exists := fields["port"]; exists {
			input.Port, err = strconv.Atoi(port)
			if err != nil || input.Port < 1 || input.Port > 65535 {
				return nil, fmt.Errorf("第 %d 行键值配置无效", lineNumber)
			}
		}
		if auth, exists := fields["auth_type"]; exists {
			switch strings.ToLower(auth) {
			case "password":
				input.AuthType = "password"
			case "private_key", "privatekey":
				input.AuthType = "private_key"
			default:
				return nil, fmt.Errorf("第 %d 行键值配置无效", lineNumber)
			}
		}
		if input.Host == "" {
			return nil, fmt.Errorf("第 %d 行键值配置无效", lineNumber)
		}
		if input.AuthType == "private_key" && input.TargetPassword != "" {
			return nil, fmt.Errorf("第 %d 行键值配置无效", lineNumber)
		}
		rows = append(rows, ImportRow{Input: input, Issues: []string{}})
		if len(rows) > 200 {
			return nil, fmt.Errorf("每次导入必须为 1～200 台机器")
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("第 %d 行键值配置无效", lineNumber+1)
	}
	return rows, nil
}
