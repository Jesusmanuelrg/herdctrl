package main

import (
	"strings"
	"testing"
)

// fakeSecrets are made here, so that this file holds nothing that looks like a secret. The part after the
// tab must never travel.
func fakeSecrets() []string {
	r := strings.NewReplacer("{s}", "aB3dE5fG7hJ9kL2mN4pQ6rS8", "{l}", "k3v9x2m7q1z8w4t6r5y0p3n8", "{h}", "3f9a1c7e5b2d8f4a6c0e9b1d7f3a5c2e", "{u}", "Q7W2E9R4T6Y1U8I3")
	var out []string
	for _, s := range []string{
		"DB_PASSWORD=\thorse42battery", "dbPassword: \thorse42battery", "POSTGRES_PASSWORD: \t'tr0ub4dor'", "password = \"\thunterhunter\"", "ADMIN_PWD=\tzebra77",
		"MY_SERVICE_TOKEN=\t{s}", "STRIPE_SECRET_KEY=\tsk_live_{s}", "stripe \trk_live_{s}", "webhook \twhsec_{s}", "OPENAI_API_KEY=\tsk-proj-{s}", "anthropic \tsk-ant-api03-{s}",
		"github \tghp_{s}", "github \tgithub_pat_{s}", "gitlab \tglpat-{s}", "herdctrl://join/\t{s}{s}", "npm \tnpm_{s}{s}", "slack \txoxb-123456789012-{s}", "slack \txapp-1-A0-{s}",
		"aws \tAKIA{u}", "aws \tASIA{u}", "aws_secret_access_key = \t{s}/{u}", "google \tAIza{s}{s}", "google \tya29.{s}{s}", "google \tGOCSPX-{s}",
		"huggingface \thf_{s}{s}", "sendgrid \tSG.{s}.{s}", "digitalocean \tdop_v1_{h}{h}", "shopify \tshpat_{h}", "supabase \tsbp_{h}{h}", "linear \tlin_api_{s}{s}",
		"age \tAGE-SECRET-KEY-1{u}{u}{u}", "telegram 123456789:\tAAE{s}{s}", "vault \thvs.{s}{s}", "databricks \tdapi{h}", "notion \tntn_{s}{s}", "doppler \tdp.pt.{s}{s}",
		"DATABASE_URL=postgres://ana:\thorse42battery@db.example.com/app", "Authorization: Bearer \t{s}", "Authorization: Basic \tYW5hOmhvcnNlNDJiYXR0ZXJ5",
		"curl -u ana:\thorse42battery https://example.com", "mysql --password=\thorse42battery", "deploy --token \t{l}", "jwt \teyJhbGciOiJI.eyJzdWIiOiIx{s}.{s}",
		"-----BEGIN OPENSSH PRIVATE KEY-----\n\t{s}{s}\n-----END OPENSSH PRIVATE KEY-----", `{"client_secret": "` + "\t{s}\"}", "X-Api-Key: \t{l}", "_authToken=\t{l}",
		"https://\t{s}@github.com/acme/app.git", "redis://:\thorse42battery@cache:6379/0", "DB_PASS=\thorse42battery", "SMTP_PASS: \tHorse42Battery", "Authorization: \t{l}", "Cookie: theme=dark; sid=\t{s}",
		"docker \tdckr_pat_{s}", "pypi \tpypi-AgEIcHlwaS5vcmc{s}{s}", "rubygems \trubygems_{h}{h}", "gitlab \tgldt-{s}", "gitlab \tglrt-{s}", "groq \tgsk_{s}{s}", "xai \txai-{s}{s}", "replicate \tr8_{s}{s}",
		"vercel \tvcp_{s}", "netlify \tnfp_{s}{s}", "neon \tnpg_{s}", "planetscale \tpscale_tkn_{s}{s}", "resend \tre_Ab3dE5fG_{s}", "tailscale \ttskey-auth-{s}", "circleci \tCCIPAT_{s}_{h}", "grafana \tglsa_{s}_{s}",
		"atlassian \tATATT3xFfGF0{s}{s}", "figma \tfigd_{s}{s}", "square \tsq0atp-{s}", "new relic \tNRAK-{u}{u}", "pulumi \tpul-{h}{h}", "twilio \tSK{h}", "mailgun \tkey-{h}", "terraform \taB3dE5fG7hJ9kL.atlasv1.{s}{s}{s}",
		"airtable \tpataB3dE5fG7hJ9kL.{h}{h}", "discord \tMTA5{s}.GQ7W2E.{s}{l}", "https://discord.com/api/webhooks/123456789012345678/\t{s}{s}", "fly \tfm2_{s}{s}", "perplexity \tpplx-{s}{s}",
		"sshpass -p \thorse42battery ssh a@b", "mysql -uroot -p\thorse42battery db", "docker login -u ana -p \thorse42battery", "redis-cli -h x -a \thorse42battery",
		"-----BEGIN PGP PRIVATE KEY BLOCK-----\n\t{s}{s}\n-----END PGP PRIVATE KEY BLOCK-----",
	} {
		out = append(out, r.Replace(s))
	}
	return out
}

func TestHiddenCharactersAreShown(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{"a\u202eb": "a�b", "a\u200bb": "a�b", "a\U000E0141b": "a�b", "a\u034fb": "a�b", "a\u3164b": "a�b", "\x1b[2J": "�[2J", "a\x80b": "a�b",
		"a\r\nb": "a\nb", "👩‍💻 ❤️ ok, ñ 日本": "👩‍💻 ❤️ ok, ñ 日本", "a\u200d\ufe0f": "a��"} {
		if got := marked(text); got != want {
			t.Errorf("%q became %q", text, got)
		}
	}
}

// Also when it was checked and sent on purpose, and behind a link that is only an example.
func TestAnInvitationNeverGoesBack(t *testing.T) {
	t.Parallel()
	if !holdsMine("see herdctrl://join/abc and herdctrl://join/"+strings.Repeat("a1", 40), nil) {
		t.Error("an invitation would go")
	}
}

func TestNoSecretTravelsInAMessageOrAFile(t *testing.T) {
	t.Parallel()
	for _, s := range fakeSecrets() {
		before, secret, _ := strings.Cut(s, "\t")
		text := before + secret
		core, _, _ := strings.Cut(strings.Trim(strings.Fields(secret)[0], `'"}`), "@")
		if got := redact("I ran this: " + text + "\nand it failed"); strings.Contains(got, core[len(core)-6:]) {
			t.Errorf("a message still holds the secret:\n%s", got)
		}
		if refusedContent("config.yaml", []byte("name: app\n"+text+"\n")) == "" {
			t.Errorf("a file was not held back:\n%s", text)
		}
	}
	for _, said := range []string{"the password is horse42battery", "mi contraseña es horse42battery", "password: zebra7"} {
		if got := redact(said); strings.Contains(got, "horse42") || strings.Contains(got, "zebra7") {
			t.Errorf("a message still holds the password: %s", got)
		}
	}
	for _, name := range []string{".env", "app/.env.production", ".envrc", "server.pem", "AuthKey_1.p8", "cert.p12", "cert.pfx", "release.jks", "app.keystore", "secrets.yml", "prod.tfvars",
		".aws/credentials", "id_ed25519", "service-account.json", "vault.kdbx", ".codex/auth.json", ".config/muse/auth.json", ".claude/.credentials.json",
		"ops/.pgpass", "deploy.ppk", ".docker/config.json", "home/.kube/config", "prod.tfstate", ".htpasswd", "prod.env", ".bash_history", "kubeconfig", "a/application_default_credentials.json", ".vault-token"} {
		if refusedName(name) == "" {
			t.Errorf("%s was not held back by its name", name)
		}
	}
}

// Code that only names a secret must still travel, or no task about a login could.
func TestCodeAboutSecretsStillTravels(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"login.ts": "const password = form.password;\nlet dbPassword: string;\nconst token = await getToken();\nif (resetToken === undefined) return;\nconst apiKey = process.env.API_KEY;",
		"conf.ts":  "secret: config.get('jwt.secret'),", "form.tsx": "password: PropTypes.string.isRequired,", "key.py": "private_key = load_pem_private_key(data)",
		"login.py": "password = request.form['password']\ntoken = os.environ[\"TOKEN\"]\naccess_token = response.json()[\"access_token\"]\nmax_tokens = 4096",
		"main.go":  "token := next(r)\nkey := p.key()\nvar passwordHash []byte", "run.sh": `TOKEN="$GITHUB_TOKEN"`,
		"compose.yaml": "POSTGRES_PASSWORD: ${POSTGRES_PASSWORD}\nmax_tokens: 128000", "README.md": "Set your password first. A token is a word. Use basic authentication and bearer tokens.",
		"clone.sh": "git clone https://github.com/acme/app.git\ncurl https://ana@example.com\nmysql --print-defaults -pfoo\nredis-cli -a $PASS\ndocker login -u ana --password-stdin", "pass.yml": "first_pass: enabled\nbypass: whatever\nkey-value: something",
		"re.py": "re_compile_the_pattern = 1\nauthorization = build_the_authorization_header(x)", "pom.xml": "<password>${env.PASSWORD}</password>", "css.css": ".glass-morphism-background-color-soft { color: red }",
	} {
		if why := refusedContent(name, []byte(text)); why != "" {
			t.Errorf("%s was held back: %s", name, why)
		}
	}
}

func TestSecretsWrittenInAFileStayHome(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"a.py": `password = "correct-horse"`, "a.ts": `apiKey: 'abcdefghijkl'`, "a.json": `{"password": "correcthorse"}`, "a.sh": `export API_KEY=abc123def456`,
		"b.sh": `SECRET=abcdefghijkl`, "notes.md": `password: correcthorsebattery`, "Dockerfile.prod": `ENV API_KEY=correcthorsebatterystaple`,
		"a.yml": `password: "$uperSecret123!"`, "a.txt": "q83vEfWk2nZ1mXc0pL9aBd7yTuIoP5sGhJ4kL6zXcVb=",
		"kubeconfig.yaml": "client-key-data: LS0tLS1CRUdJTiBSU0EgUFJJVkFURSBLRVktLS0tLQpNSUlFb3dJQkFBS0NBUUVBdGVzdA==\n",
		"server.key.txt":  "PuTTY-User-Key-File-3: ssh-ed25519\nEncryption: none\n",
		"settings.xml":    `<password>horse42battery</password>`,
		"docker.json":     `{"auths":{"ghcr.io":{"auth":"amFuOmdocF9hYmNkZWZnaGlqa2xtbm9w"}}}`,
	} {
		if refusedContent(name, []byte(text+"\n")) == "" {
			t.Errorf("%s would be sent: %s", name, text)
		}
	}
}
