package tools

import (
	"encoding/json"
	"strings"
	"testing"

	"harness/internal/session"
)

// Item 351 check 4: figures the user typed are charted as given and recorded as theirs;
// invented examples stay recorded as examples; any other source word is refused.
func TestUserFiguresAreChartedAsTheirs351(t *testing.T) {
	tool := NewVisualization(nil)
	rows := []any{map[string]any{"month": "May", "spend": 120}, map[string]any{"month": "June", "spend": 95}}
	draw := func(source string) (map[string]any, error) {
		args := map[string]any{"view": "bar", "sample_rows": rows, "label": "month", "value": "spend"}
		if source != "" {
			args["rows_source"] = source
		}
		detail := tool.CallDetailed(t.Context(), &session.Session{}, args)
		if detail.Err != nil {
			return nil, detail.Err
		}
		var data map[string]any
		if err := json.Unmarshal([]byte(mustJSON(t, detail.Metadata["visualization"])), &data); err != nil {
			return nil, err
		}
		return data, nil
	}
	user, err := draw("user")
	if err != nil {
		t.Fatal(err)
	}
	if user["user_figures"] != true || user["sample"] != nil || !strings.Contains(mustJSON(t, user), `"text":"120"`) {
		t.Fatalf("user figures: %v", user)
	}
	for _, source := range []string{"", "invented"} {
		example, err := draw(source)
		if err != nil {
			t.Fatal(err)
		}
		if example["sample"] != true || example["user_figures"] != nil {
			t.Fatalf("%q: %v", source, example)
		}
	}
	if _, err := draw("guessed"); err == nil || !strings.Contains(err.Error(), "rows_source must be user or invented") {
		t.Fatalf("an unknown source: %v", err)
	}
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	out, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}
