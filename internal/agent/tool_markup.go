package agent

import (
	"crypto/rand"
	"encoding/json"
	"encoding/xml"
	"regexp"
	"strings"
)

var (
	toolMarkupTag   = regexp.MustCompile(`\\?<(/?)[|｜]DSML[|｜]\s*`)
	toolMarkupBlock = regexp.MustCompile(`(?s)<[|｜]DSML[|｜]\s*calls\s*>.*?\\?</[|｜]DSML[|｜]\s*calls\s*>`)
	toolMarkupStart = regexp.MustCompile(`\\?</?[|｜]DSML(?:[|｜]|\s|$)`)
)

type markupCalls struct {
	XMLName xml.Name `xml:"calls"`
	Calls   []struct {
		Name       string `xml:"name,attr"`
		Parameters []struct {
			Name     string `xml:"name,attr"`
			IsString string `xml:"string,attr"`
			Value    string `xml:",chardata"`
		} `xml:"parameter"`
	} `xml:"invoke"`
}

// CleanToolMarkup removes complete tool blocks and any incomplete protocol tail
// from assistant text. Historical replies may still contain the original output.
func CleanToolMarkup(text string) string {
	text = toolMarkupBlock.ReplaceAllString(text, "")
	if tail := toolMarkupStart.FindStringIndex(text); tail != nil {
		text = text[:tail[0]]
	}
	return strings.TrimSpace(text)
}

func recoverToolMarkup(reply message) (message, bool) {
	markup := toolMarkupBlock.FindAllString(reply.Content, -1)
	if len(reply.ToolCalls) != 0 {
		reply.Content = CleanToolMarkup(reply.Content)
		return reply, true
	}
	if !toolMarkupStart.MatchString(reply.Content) {
		return reply, true
	}
	remaining := toolMarkupBlock.ReplaceAllString(reply.Content, "")
	reply.Content = CleanToolMarkup(reply.Content)
	if len(markup) == 0 || toolMarkupStart.MatchString(remaining) {
		return reply, false
	}
	var recovered []toolCall
	for _, block := range markup {
		var decoded markupCalls
		if err := xml.Unmarshal([]byte(toolMarkupTag.ReplaceAllString(block, "<${1}")), &decoded); err != nil || len(decoded.Calls) == 0 {
			return reply, false
		}
		for _, entry := range decoded.Calls {
			params := make(map[string]json.RawMessage, len(entry.Parameters))
			for _, param := range entry.Parameters {
				if param.Name == "" || params[param.Name] != nil {
					return reply, false
				}
				switch param.IsString {
				case "true":
					params[param.Name], _ = json.Marshal(param.Value)
				case "false":
					value := json.RawMessage(strings.TrimSpace(param.Value))
					if !json.Valid(value) {
						return reply, false
					}
					params[param.Name] = value
				default:
					return reply, false
				}
			}
			if entry.Name == "" {
				return reply, false
			}
			args, err := json.Marshal(params)
			if err != nil {
				return reply, false
			}
			call := toolCall{ID: "call_" + rand.Text(), Type: "function"}
			call.Function.Name, call.Function.Arguments = entry.Name, string(args)
			recovered = append(recovered, call)
		}
	}
	reply.ToolCalls = recovered
	return reply, true
}
