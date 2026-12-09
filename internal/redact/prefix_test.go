package redact

import (
	"slices"
	"testing"
)

// A password under a prefixed name, as in .env files and compose files, is
// a password (review finding: `_` is a word character, so \b before
// "password" never matched inside DB_PASSWORD).
func TestFindsPrefixedPasswordNames(t *testing.T) {
	for _, text := range []string{
		"DB_PASSWORD=hunter2xyz",
		"POSTGRES_PASSWORD=Pg9secret",
		"PGPASSWORD=s3cr3tpass psql -h db",
		"MYSQL_ROOT_PASSWORD='rootpw2024'",
		`db_password: "Hunter2!x"`,
		`export DB_PASSWORD="hunter2xyz"`,
		"REDIS-PASSWD=r3disPass",
		`{"admin_pwd": "Adm1n!pass"}`,
	} {
		if k := Kinds(text); !slices.Contains(k, "password") {
			t.Errorf("Kinds(%q) = %v, want password", text, k)
		}
		if got := Redact(text); got == text {
			t.Errorf("Redact(%q) left it", text)
		}
	}
}

// The code-versus-literal rules hold for prefixed names too.
func TestPrefixedPasswordCodeIsNotASecret(t *testing.T) {
	for _, text := range []string{
		"password = new_password",
		"DB_PASSWORD=$DB_PASSWORD",
		"PGPASSWORD=${PGPASSWORD}",
		"db_password = os.environ['DB_PASSWORD']",
		"user_password = form.password",
		"DB_PASSWORD=db_password",
		"db_password = password",
		"password_hash = bcrypt(password)",
		"old_password: rotate it monthly",
		"POSTGRES_PASSWORD: <your-password>",
	} {
		if got := Find(text); len(got) != 0 {
			t.Errorf("Find(%q) = %v, want none", text, got)
		}
	}
}
