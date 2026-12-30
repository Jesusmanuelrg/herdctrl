package main

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"math"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	tooLarge    = 5 << 20
	imageTooBig = 1 << 20
)

type Withheld struct{ Path, Reason string }

var wholeLink = regexp.MustCompile(`herdctrl://join/[A-Za-z0-9_\-]{40,}`)

var secrets = []struct {
	pattern *regexp.Regexp
	with    string
}{
	{regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY(?: BLOCK)?-----(?:.*?-----END [A-Z ]*PRIVATE KEY(?: BLOCK)?-----|.*)`), "[redacted]"},
	{wholeLink, "[redacted]"}, // Whoever has it can join.
	{regexp.MustCompile(`\bpst_[A-Za-z0-9_\-]{20,}`), "[redacted]"},
	{regexp.MustCompile(`\bgl(?:pat|dt|rt|cbt|ptt|ft|soat|oas|agent)-[A-Za-z0-9_\-]{20,}`), "[redacted]"},
	{regexp.MustCompile(`\bnpm_[A-Za-z0-9]{30,}`), "[redacted]"},
	{regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.\-]{0,31}://[^\s/:@]*:)[^\s/@]+@`), "${1}[redacted]@"},
	{regexp.MustCompile(`(?i)\b(https?://)[A-Za-z0-9_\-]{16,}@`), "${1}[redacted]@"}, // a token without a name, as in a remote of git
	{regexp.MustCompile(`(?i)(\b(?:machine\s+\S+|default)(?:\s+login\s+\S+)?\s+password\s+)\S+`), "${1}[redacted]"},
	{regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]{20,}`), "[redacted]"},
	{regexp.MustCompile(`\b[sr]k_(?:live|test)_[A-Za-z0-9]{16,}`), "[redacted]"},
	{regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`), "[redacted]"},
	{regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`), "[redacted]"},
	{regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9\-]{10,}`), "[redacted]"},
	{regexp.MustCompile(`(?i)hooks\.slack\.com/services/[A-Za-z0-9]+/[A-Za-z0-9]+/[A-Za-z0-9]+`), "[redacted]"},
	{regexp.MustCompile(`\bxapp-[A-Za-z0-9\-]{16,}`), "[redacted]"},
	{regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`), "[redacted]"},
	{regexp.MustCompile(`\bAIza[0-9A-Za-z_\-]{30,}`), "[redacted]"},
	{regexp.MustCompile(`\b(?:ya29\.|GOCSPX-|whsec_|hf_|ntn_|lin_api_|hvs\.|dp\.[a-z]{2,8}\.)[A-Za-z0-9_\-]{20,}`), "[redacted]"},
	{regexp.MustCompile(`\b(?:do[a-z]_v1_|shp(?:at|ca|pa|ss)_|sbp_|dapi)[a-f0-9]{32,}`), "[redacted]"},
	{regexp.MustCompile(`\b(?:dckr_[a-z]{3}_|gsk_|r8_|vcp_|nfp_|figd_|pplx-|xai-|glsa_|CCIPAT_|pypi-AgE|ATATT3x|ATBB|fm2_|sq0[a-z]{3}-|tskey-[a-z]+-|pscale_[a-z]+_)[A-Za-z0-9_\-]{20,}`), "[redacted]"},
	{regexp.MustCompile(`\b(?:npg_[A-Za-z0-9]{12,}|re_[A-Za-z0-9]{6,}_[A-Za-z0-9]{16,}|NRAK-[A-Z0-9]{20,}|pat[A-Za-z0-9]{14}\.[a-f0-9]{40,}|[A-Za-z0-9]{14}\.atlasv1\.[A-Za-z0-9_\-]{40,})`), "[redacted]"},
	{regexp.MustCompile(`\b(?:rubygems_|sntryu_|pul-|bk[a-z]{2}_|key-|SK)[a-f0-9]{32,}\b`), "[redacted]"},
	{regexp.MustCompile(`\b[MNO][A-Za-z0-9_\-]{22,}\.[A-Za-z0-9_\-]{6}\.[A-Za-z0-9_\-]{27,}`), "[redacted]"}, // Discord
	{regexp.MustCompile(`(?i)(discord(?:app)?\.com/api/webhooks/[0-9]+/)[A-Za-z0-9_\-]{20,}`), "${1}[redacted]"},
	{regexp.MustCompile(`\bSG\.[A-Za-z0-9_\-]{16,}\.[A-Za-z0-9_\-]{16,}`), "[redacted]"},
	{regexp.MustCompile(`\bAGE-SECRET-KEY-1[0-9A-Z]{40,}`), "[redacted]"},
	{regexp.MustCompile(`\b[0-9]{8,10}:AA[A-Za-z0-9_\-]{30,}`), "[redacted]"}, // Telegram
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}`), "[redacted]"},
	{regexp.MustCompile(`(?i)(\bcookie:\s*)[^\n'"]*=[^\s;'"]{16,}[^\n'"]*`), "${1}[redacted]"},
	{regexp.MustCompile(`(?i)(<([a-z0-9_.-]*(?:password|secret|token|api-?key))>)[^<>\s${][^<>\s]{3,}(</)`), "${1}[redacted]${3}"},
	{regexp.MustCompile(`(?i)(\b(?:sshpass|(?:mysql|mysqldump|mysqladmin)\b[^\n]*?|docker\s+login\b[^\n]*?)\s-p\s*['"]?|\bredis-cli\b[^\n]*?\s-a\s*['"]?)[^\s'"$-][^\s'"]{3,}`), "${1}[redacted]"},
	{regexp.MustCompile(`(?i)(authorization['"]?\s*[:=]\s*['"]?basic)\s+[A-Za-z0-9+/]{8,}=*`), "${1} [redacted]"},
	{regexp.MustCompile(`(?i)(\bcurl\b[^\n]*?\s(?:-u|--user)[ =]?['"]?[^\s:'"]+:)[^\s'"$]+`), "${1}[redacted]"},
	{regexp.MustCompile(`(?i)(--[a-z-]*(?:password|passwd|token|secret|api-?key)[ =]['"]?)[^\s'"$<\[-][^\s'"]{5,}`), "${1}[redacted]"},
	{regexp.MustCompile(`(?i)\b(bearer)\s+[A-Za-z0-9._\-~+/]{16,}=*`), "${1} [redacted]"},
	{regexp.MustCompile(`LS0tLS1CRUdJTi[A-Za-z0-9+/=]*`), "[redacted]"}, // a PEM key in base64, as kubeconfig has it
	{regexp.MustCompile(`(?s)PuTTY-User-Key-File-.*`), "[redacted]"},
	{regexp.MustCompile(`("auth"\s*:\s*")[A-Za-z0-9+/=]{16,}"`), `${1}[redacted]"`}, // Docker
}

var (
	// A secret by its name. In a message every match goes. In a file, see looksReal.
	named = regexp.MustCompile(`(?i)\b([a-z0-9_-]*(?:password|passwd|passphrase|pwd|(?:db|database|smtp|mail|mysql|postgres|pg|redis|admin|root|user)[_-]?pass|secret|api[_-]?key|access[_-]?(?:token|key)|auth[_-]?token|private[_-]?key))` +
		`(['"]?\s*[:=]\s*)(['"]?)([^\s'"]{4,})(['"]?)`)
	told     = regexp.MustCompile(`(?i)\b((?:password|passphrase|contraseña)\s+(?:is|es)\s+['"]?)[^\s'"]{4,}`)
	plain    = regexp.MustCompile(`^[^()\[\]{}<>.,;$]*[0-9][^()\[\]{}<>.,;$]*$`)
	bareKey  = regexp.MustCompile(`^[A-Za-z0-9+/]{43}=$`)
	filledIn = regexp.MustCompile(`^\$([{(]|[A-Z_][A-Z0-9_]*[);,]?$)`)
	code     = []string{".c", ".cc", ".cjs", ".cpp", ".cs", ".dart", ".ex", ".go", ".h", ".java", ".js", ".jsx", ".kt", ".m", ".mjs", ".php",
		".py", ".rb", ".rs", ".scala", ".svelte", ".swift", ".ts", ".tsx", ".vue"}
	assignment = regexp.MustCompile(`(?i)\b(\w*(?:key|token|secret|passw(?:or)?d|pwd|credential|authorization|cookie)\w*)['"]?\s*[:=]\s*['"]?([A-Za-z0-9+/_.~-]{20,}=*)(\(?)`)
	neverSend  = []string{".env*", "*.env", "*.pem", "*.key", "id_rsa*", "id_dsa*", "id_ecdsa*", "id_ed25519*", "credentials*",
		"secrets.*", "*.tfvars", "service-account*.json", "service_account*.json", "*.p8", "*.p12", "*.pfx", "*.jks", "*.keystore", "*.kdbx",
		".netrc", ".npmrc", ".pypirc", ".pgpass", "*.ppk", "*.tfstate", "*.tfstate.backup", ".htpasswd", ".git-credentials",
		"application_default_credentials.json", "kubeconfig*", ".dockercfg", ".s3cfg", ".boto", ".vault-token", ".my.cnf", "pgpass.conf", "*.ovpn", ".*_history"}
	neverSendAt = []string{".docker/config.json", ".kube/config", ".codex/auth.json", ".config/muse/auth.json", ".claude/.credentials.json", ".config/gh/hosts.yml"}
	knownBinary = []string{"\x89PNG\r\n\x1a\n", "\xff\xd8\xff", "GIF87a", "GIF89a", "\x00\x00\x01\x00", "wOFF", "wOF2", "%PDF-"}
)

func redact(text string) string {
	return known(named.ReplaceAllString(told.ReplaceAllString(text, "${1}[redacted]"), "${1}${2}[redacted]"))
}

// known replaces what is a secret by its own shape.
func known(text string) string {
	for _, s := range secrets {
		text = s.pattern.ReplaceAllString(text, s.with)
	}
	return assignment.ReplaceAllStringFunc(text, func(found string) string {
		m := assignment.FindStringSubmatch(found)
		if m[3] != "" { // a call, such as token = next()
			return found
		}
		if bits := entropy(m[2]); bits > 4 || bits > 3.5 && strings.ContainsAny(m[2], "0123456789") && !strings.Contains(m[2], ".") {
			return strings.TrimSuffix(found, m[2]) + "[redacted]"
		}
		return found
	})
}

func entropy(s string) float64 {
	counts := map[rune]float64{}
	for _, r := range s {
		counts[r]++
	}
	bits, n := 0.0, float64(utf8.RuneCountInString(s))
	for _, c := range counts {
		bits -= c / n * math.Log2(c/n)
	}
	return bits
}

func refusedName(file string) string {
	name := strings.ToLower(path.Base(file))
	if slices.ContainsFunc(neverSendAt, func(at string) bool {
		return strings.ToLower(file) == at || strings.HasSuffix(strings.ToLower(file), "/"+at)
	}) {
		return "its name looks like a secret file"
	}
	for _, shape := range neverSend {
		if ok, _ := path.Match(shape, name); ok {
			return "its name looks like a secret file"
		}
	}
	return ""
}

// looksReal tells a written-down secret from code that only names one, such as password = form.value.
func looksReal(file string, m []string) bool {
	quote, value := m[3], m[4]
	if len(value) < 6 || filledIn.MatchString(value) {
		return false
	}
	return quote != "" || plain.MatchString(value) || !slices.Contains(code, strings.ToLower(path.Ext(file)))
}

func refusedContent(file string, data []byte) string {
	text := string(data)
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		known := false
		for _, start := range knownBinary {
			known = known || strings.HasPrefix(text, start)
		}
		if !known || len(data) > imageTooBig {
			return "unknown or large binary"
		}
	}
	real := slices.ContainsFunc(named.FindAllStringSubmatch(text, -1), func(m []string) bool { return looksReal(file, m) })
	if real || known(text) != text || bareKey.MatchString(strings.TrimSpace(text)) {
		return "holds something that looks like a secret"
	}
	return ""
}

// mine is my herdctrl key, and the secrets of my invitations and with my people, in each way they could be written down. With the
// key, anyone could open my tasks and send results in my name.
func (a *app) mine() []string {
	raw := [][]byte{a.me.seed}
	for _, p := range a.peers {
		raw = append(raw, p.Secrets...)
	}
	invites, _ := a.invites()
	for _, inv := range invites {
		raw = append(raw, inv.Secret)
	}
	var out []string
	if c, err := a.cloud(); err == nil && c.Session != "" {
		out = append(out, c.Session)
	}
	for _, b := range raw {
		if len(b) < 16 {
			continue
		}
		out = append(out, string(b), hex.EncodeToString(b), strings.ToUpper(hex.EncodeToString(b)), base64.RawStdEncoding.EncodeToString(b),
			base64.RawURLEncoding.EncodeToString(b))
	}
	return out
}

func holdsMine(text string, mine []string) bool {
	if wholeLink.MatchString(text) { // An invitation holds its secret in another encoding.
		return true
	}
	return slices.ContainsFunc(mine, func(m string) bool { return strings.Contains(text, m) })
}

func hideMine(text string, mine []string) string {
	for _, m := range mine {
		text = strings.ReplaceAll(text, m, "[redacted]")
	}
	return text
}
