package agent

import (
	"strings"
	"testing"
)

func TestTheCalculatorWorksOutArithmetic(t *testing.T) {
	for expression, want := range map[string]string{
		"1 + 2 * 3":            "7",
		"(1 + 2) * 3":          "9",
		"18 / 100 * 2450":      "441",
		"0.1 + 0.2":            "0.3",
		"10 / 4":               "2.5",
		"1 / 3":                "0.333333333333",
		"17 % 5":               "2",
		"-2 ** 2":              "-4",
		"2 ** 3 ** 2":          "512",
		"2 ** -1":              "0.5",
		"2 * -3":               "-6",
		"9007199254740993 + 1": "9007199254740994",
	} {
		if got, err := calculate(expression); err != nil || got != want {
			t.Errorf("%s = %q, %v, want %s", expression, got, err, want)
		}
	}
}

func TestTheCalculatorRefusesEverythingElse(t *testing.T) {
	for _, expression := range []string{"", "1 +", "(1", "1 2", "2,450 * 2", "os.Exit(1)", "1 / 0", "5 % 0", "1.5 % 2",
		"0 ** -1", "2 ** 0.5", "10 ** 101", "(10 ** 100) ** 100 ** 1", strings.Repeat("1+", 150) + "1", strings.Repeat("(", 150)} {
		if got, err := calculate(expression); err == nil {
			t.Errorf("%q = %s, want an error", expression, got)
		}
	}
}

func TestTheClockNeedsARealTimeZone(t *testing.T) {
	if got, err := currentTime("Asia/Kolkata"); err != nil || !strings.HasSuffix(got, "(Asia/Kolkata)") {
		t.Errorf("got %q, %v", got, err)
	}
	if _, err := currentTime("Mars/Olympus"); err == nil || !strings.Contains(err.Error(), "Mars/Olympus") {
		t.Errorf("got %v, want an error that names the time zone", err)
	}
}

func TestTheDocsSearchFindsTheNoteAboutTheQuestion(t *testing.T) {
	for question, title := range map[string]string{
		"does tracing slow my app down?":    "Does tracing slow down LLM calls?",
		"what happens when MongoDB is down": "What if MongoDB is down?",
		"are my prompts stored?":            "Are prompts stored?",
	} {
		if got := searchDocs(question); !strings.HasPrefix(got, "## "+title) {
			t.Errorf("%q found %.60q, want %q first", question, got, title)
		}
	}
	if got := searchDocs("zebra"); got != "No matching notes." {
		t.Errorf("got %q for a question no note is about", got)
	}
}

func TestTheStandInPicksTheRightTool(t *testing.T) {
	for question, want := range map[string]string{
		"what is 18% of 2,450?":          `calculator {"expression":"18 / 100 * 2450"}`,
		"(12 + 8) * 3 please":            `calculator {"expression":"(12 + 8) * 3"}`,
		"what time is it?":               `current_time {"timezone":"UTC"}`,
		"does tracing slow my app down?": `search_docs {"query":"does tracing slow my app down?"}`,
	} {
		name, arguments := pickTool(question)
		if got := name + " " + arguments; got != want {
			t.Errorf("%q picked %s, want %s", question, got, want)
		}
	}
}
