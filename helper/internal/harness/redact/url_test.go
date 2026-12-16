package redact

import "testing"

func TestAPasswordInAURLIsHidden(t *testing.T) {
	for in, want := range map[string]string{
		"postgres://app:hunter2pw@db/main":       "postgres://app:[redacted]@db/main",
		"redis://:hunter2pw@cache:6379/0":        "redis://:[redacted]@cache:6379/0",
		"REDIS_URL=redis://:hunter2pw@cache":     "REDIS_URL=redis://:[redacted]@cache",
		`{"url":"rediss://:hunter2pw@cache"}`:    `{"url":"rediss://:[redacted]@cache"}`,
		"redis://:one2three@a redis://:four5@b":  "redis://:[redacted]@a redis://:[redacted]@b",
		"see http://:8080/status":                "see http://:8080/status",
		"http://localhost:8080/@scope/package":   "http://localhost:8080/@scope/package",
		"ssh://git@example.com:22/team/repo.git": "ssh://git@example.com:22/team/repo.git",
		"https://example.com/a:b@c":              "https://example.com/a:b@c",
	} {
		if got := String(in); got != want {
			t.Errorf("%s\n got %s\nwant %s", in, got, want)
		}
	}
}
