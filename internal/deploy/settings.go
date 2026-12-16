package deploy

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/blagojsk/machinator/internal/model"
)

// An application's runtime settings become one compose override written
// beside its compose file and passed as another -f on every compose call.
// The repository's own compose file is never edited: a setting that is
// removed simply disappears from the override the next deploy writes, and an
// application with no settings has no override at all.

// SettingsFile is the compose override an application's runtime settings are
// rendered into.
const SettingsFile = "machinator.settings.yml"

// settingsYAML renders the settings as a compose override. Every value it
// writes has already been through [model.RuntimeSettings.Validate], and
// every map it walks is walked in sorted order, so the same settings are the
// same bytes on every host and every deploy.
//
// A value under Extra is written as JSON, which is YAML: it is the one part
// of the file whose shape this package does not model, and re-encoding it by
// hand would be inventing a second YAML writer to get wrong.
func settingsYAML(s model.RuntimeSettings) []byte {
	var b strings.Builder
	b.WriteString("# Written by machinator: the application's runtime settings.\n")
	b.WriteString("services:\n")
	for _, name := range s.ServiceNames() {
		// A service with nothing set would be written as a key with no
		// mapping under it, which compose reads as null and refuses.
		if s.Services[name].Empty() {
			continue
		}
		fmt.Fprintf(&b, "  %s:\n", name)
		writeService(&b, s.Services[name])
	}
	if named := namedVolumes(s); len(named) > 0 {
		// A compose file that mounts a named volume it does not declare is
		// refused outright, and the declaration belongs with the mount that
		// needed it rather than in the application's repository.
		b.WriteString("volumes:\n")
		for _, volume := range named {
			fmt.Fprintf(&b, "  %s: {}\n", volume)
		}
	}
	return []byte(b.String())
}

// writeService writes one service's keys, the modelled ones in a fixed order
// and Extra's after them.
func writeService(b *strings.Builder, s model.ServiceSettings) {
	if s.Restart != "" {
		fmt.Fprintf(b, "    restart: %s\n", quoteYAML(string(s.Restart)))
	}
	if s.CPUs > 0 {
		fmt.Fprintf(b, "    cpus: %s\n", strconv.FormatFloat(s.CPUs, 'f', -1, 64))
	}
	if s.Memory > 0 {
		fmt.Fprintf(b, "    mem_limit: %d\n", s.Memory)
	}
	writeList(b, "ports", s.Ports)
	writeList(b, "volumes", s.Volumes)
	if len(s.Labels) > 0 {
		b.WriteString("    labels:\n")
		for _, key := range sortedKeys(s.Labels) {
			fmt.Fprintf(b, "      %s: %s\n", quoteYAML(key), quoteYAML(s.Labels[key]))
		}
	}
	if s.Healthcheck != nil {
		writeHealthcheck(b, *s.Healthcheck)
	}
	for _, key := range sortedAnyKeys(s.Extra) {
		fmt.Fprintf(b, "    %s: %s\n", key, compactJSON(s.Extra[key]))
	}
}

// writeHealthcheck writes the check as compose's CMD form: an argv, never a
// shell string, so nothing in it is word-split or expanded on the host.
func writeHealthcheck(b *strings.Builder, h model.Healthcheck) {
	b.WriteString("    healthcheck:\n")
	quoted := make([]string, 0, len(h.Test)+1)
	quoted = append(quoted, quoteYAML("CMD"))
	for _, arg := range h.Test {
		quoted = append(quoted, quoteYAML(arg))
	}
	fmt.Fprintf(b, "      test: [%s]\n", strings.Join(quoted, ", "))
	if h.IntervalSeconds > 0 {
		fmt.Fprintf(b, "      interval: %s\n", quoteYAML(fmt.Sprintf("%ds", h.IntervalSeconds)))
	}
	if h.TimeoutSeconds > 0 {
		fmt.Fprintf(b, "      timeout: %s\n", quoteYAML(fmt.Sprintf("%ds", h.TimeoutSeconds)))
	}
	if h.Retries > 0 {
		fmt.Fprintf(b, "      retries: %d\n", h.Retries)
	}
}

// writeList writes one of the two string lists a service carries, each entry
// quoted so a mapping like "8080:80" is never read as a YAML key.
func writeList(b *strings.Builder, key string, values []string) {
	if len(values) == 0 {
		return
	}
	fmt.Fprintf(b, "    %s:\n", key)
	for _, v := range values {
		fmt.Fprintf(b, "      - %s\n", quoteYAML(v))
	}
}

// namedVolumes is every volume source across the settings that is a name
// rather than a path on the host, sorted and deduplicated.
func namedVolumes(s model.RuntimeSettings) []string {
	seen := make(map[string]bool)
	for _, name := range s.ServiceNames() {
		for _, mapping := range s.Services[name].Volumes {
			if source, named := model.VolumeSource(mapping); named {
				seen[source] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for v := range seen {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

// compactJSON renders one Extra value. json.Marshal sorts a map's keys, so
// the same settings render byte for byte the same; a value it cannot encode
// -- which nothing decoded from the store's own JSONB can be -- becomes null
// rather than breaking the file.
func compactJSON(v any) string {
	body, err := json.Marshal(v)
	if err != nil {
		return "null"
	}
	return string(body)
}

// sortedAnyKeys gives Extra a fixed order, as sortedKeys does for the string
// maps beside it.
func sortedAnyKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
