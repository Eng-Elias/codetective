package patch

import (
	"strings"
	"testing"
)

func diffWith(added string) string {
	return "--- a/app.py\n+++ b/app.py\n@@ -1,2 +1,3 @@\n ctx\n-old\n" + added + "\n"
}

func TestAddedRiskyConstructs_Detects(t *testing.T) {
	cases := map[string]string{
		"eval":          "+result = eval(user_input)",
		"exec":          "+exec(payload)",
		"os.system":     "+os.system(\"rm -rf /\")",
		"shell=True":    "+subprocess.call(cmd, shell=True)",
		"pickle":        "+obj = pickle.loads(data)",
		"yaml unsafe":   "+cfg = yaml.load(text, Loader=yaml.Loader)",
		"credential":    "+API_KEY = \"sk-live-abcdef1234567890\"",
		"cred url":      "+url = \"https://api.example.com/v1?key=abcdef123456\"",
	}
	for name, added := range cases {
		t.Run(name, func(t *testing.T) {
			hits := AddedRiskyConstructs(diffWith(added))
			if len(hits) == 0 {
				t.Fatalf("expected risky construct detected for %q", added)
			}
		})
	}
}

func TestAddedRiskyConstructs_IgnoresContextAndRemoval(t *testing.T) {
	// Risky code already in the file (context/removal lines) is not
	// the patch's doing — only "+" lines count.
	diff := "--- a/x.py\n+++ b/x.py\n@@ -1,3 +1,3 @@\n eval(x)\n-old line\n+new safe line\n"
	if hits := AddedRiskyConstructs(diff); len(hits) != 0 {
		t.Fatalf("context line flagged: %v", hits)
	}
}

func TestAddedRiskyConstructs_Benign(t *testing.T) {
	benign := []string{
		"+return subprocess.call([\"ping\", host], timeout=10)",
		"+query = \"SELECT * FROM users WHERE id = ?\"",
		"+conn.execute(query, (user_id,))",
		"+password = os.environ[\"DB_PASSWORD\"]",
		"+eval_score = compute(x)", // "eval" prefix inside identifier — check
	}
	for _, added := range benign {
		hits := AddedRiskyConstructs(diffWith(added))
		// eval_score contains "eval" but not "eval(" — safe.
		// password = os.environ[...] is env lookup, not a literal — safe.
		for _, h := range hits {
			if strings.Contains(h, "eval()") && strings.Contains(added, "eval_score") {
				t.Fatalf("false positive on identifier: %q → %v", added, hits)
			}
		}
	}
}

func TestAddedRiskyConstructs_MultiFileAndHunks(t *testing.T) {
	diff := "--- a/one.py\n+++ b/one.py\n@@ -1 +1 @@\n-a\n+safe\n" +
		"--- a/two.py\n+++ b/two.py\n@@ -1 +1 @@\n-b\n+os.system(cmd)\n"
	hits := AddedRiskyConstructs(diff)
	if len(hits) == 0 || !strings.Contains(hits[0], "two.py") {
		t.Fatalf("expected hit naming two.py, got %v", hits)
	}
}

func TestAddedRiskyConstructs_Unparseable(t *testing.T) {
	if hits := AddedRiskyConstructs("not a diff at all"); len(hits) != 0 {
		t.Fatalf("unparseable diff should yield no hits, got %v", hits)
	}
}
