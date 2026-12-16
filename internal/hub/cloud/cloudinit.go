package cloud

import (
	"encoding/json"
	"strings"
)

// InstallEnvFile is where a provisioned server's first boot keeps the two tokens until the installer has read them.
const InstallEnvFile = "/run/machinator/install.env"

// CloudInit builds the #cloud-config body a provisioned server's first boot
// runs: a write_files entry that holds the new host's token (and the hub's
// GitHub token, when set) in a root-owned 0600 file, and one runcmd that
// fetches the installer to a file, runs `agent --hub <public URL> --env-file`
// on it, and removes the installer and the file, so no token is on any
// command line.
//
// hostToken never appears anywhere but here and the request this becomes
// part of: it is generated once, by the store, for a host nobody has shown
// it to, and cloud-init is the only place it travels.
func CloudInit(installerURL, publicURL, hostToken, githubToken string) string {
	content := "MACHINATOR_AGENT_TOKEN=" + hostToken + "\n"
	if githubToken != "" {
		content += "MACHINATOR_GITHUB_TOKEN=" + githubToken + "\n"
	}
	quoted, _ := json.Marshal(content)

	var b strings.Builder
	b.WriteString("#cloud-config\n")
	b.WriteString("write_files:\n")
	b.WriteString("  - path: " + InstallEnvFile + "\n")
	b.WriteString("    owner: root:root\n")
	b.WriteString("    permissions: '0600'\n")
	b.WriteString("    content: " + string(quoted) + "\n")
	b.WriteString("runcmd:\n")
	b.WriteString("  - |\n")
	b.WriteString("    f=$(mktemp)\n")
	b.WriteString("    curl -fsSL " + shellQuote(installerURL) + ` -o "$f" && sh "$f" agent --hub ` +
		shellQuote(publicURL) + " --env-file " + InstallEnvFile + "\n")
	b.WriteString("    rc=$?\n")
	b.WriteString(`    rm -f "$f" ` + InstallEnvFile + "\n")
	b.WriteString(`    exit "$rc"` + "\n")
	return b.String()
}

// shellQuote wraps s in single quotes for the one shell command CloudInit
// writes, escaping an embedded single quote the way POSIX sh requires:
// close the quote, escape it, reopen. A hub's own URL never needs it, but a
// caller-supplied installer URL is exactly the kind of string this package
// never trusts to a shell unquoted.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
