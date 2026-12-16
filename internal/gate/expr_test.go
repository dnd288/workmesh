package gate

import (
	"encoding/json"
	"testing"
)

func TestEvaluateExprPlaybookExpressions(t *testing.T) {
	tests := []struct {
		name string
		expr string
		env  map[string]any
		want bool
	}{
		{
			name: "dotted nested identifier true",
			expr: "item.needs_research == true",
			env: map[string]any{
				"item": map[string]any{"needs_research": true},
			},
			want: true,
		},
		{
			name: "dotted nested identifier missing field fails closed",
			expr: "item.needs_research == true",
			env: map[string]any{
				"item": map[string]any{},
			},
			want: false,
		},
		{
			name: "flat dotted key fallback",
			expr: "item.needs_balance_sim == true",
			env: map[string]any{
				"item.needs_balance_sim": true,
			},
			want: true,
		},
		{
			name: "jev triage code_bug route match",
			expr: "root_cause == 'code_bug' && min_confidence >= 0.70 && safe_auto_retry >= 0.65",
			env: map[string]any{
				"root_cause":      "code_bug",
				"min_confidence":  0.82,
				"safe_auto_retry": 0.75,
			},
			want: true,
		},
		{
			name: "jev triage low confidence fails route",
			expr: "root_cause == 'code_bug' && min_confidence >= 0.70 && safe_auto_retry >= 0.65",
			env: map[string]any{
				"root_cause":      "code_bug",
				"min_confidence":  0.69,
				"safe_auto_retry": 0.90,
			},
			want: false,
		},
		{
			name: "balance kpi assert-json expression pass",
			expr: "win_rate_min >= 0.38 && win_rate_max <= 0.62 && overflow == false",
			env: map[string]any{
				"win_rate_min": 0.42,
				"win_rate_max": 0.58,
				"overflow":     false,
			},
			want: true,
		},
		{
			name: "balance kpi assert-json missing overflow fails closed",
			expr: "win_rate_min >= 0.38 && win_rate_max <= 0.62 && overflow == false",
			env: map[string]any{
				"win_rate_min": 0.42,
				"win_rate_max": 0.58,
			},
			want: false,
		},
		{
			name: "parentheses, unary not, and double-quoted strings with escapes",
			expr: `!(root_cause == "env\"error") && (matches_canon >= 0.85 || force == true)`,
			env: map[string]any{
				"root_cause":    "code_bug",
				"matches_canon": 0.85,
				"force":         false,
			},
			want: true,
		},
		{
			name: "operator precedence && tighter than ||",
			expr: "a == 1 || b == 2 && c == 3",
			env: map[string]any{
				"a": 1,
				"b": 9,
				"c": 9,
			},
			want: true,
		},
		{
			name: "int float json.Number interoperability and negative numbers",
			expr: "count > -5 && ratio <= 1.5 && exact == 42",
			env: map[string]any{
				"count": -2,
				"ratio": json.Number("1.25"),
				"exact": int64(42),
			},
			want: true,
		},
		{
			name: "bare boolean identifier and negation",
			expr: "enabled && !disabled",
			env: map[string]any{
				"enabled":  true,
				"disabled": false,
			},
			want: true,
		},
		{
			name: "null comparison",
			expr: "err_msg == null && tag != nil",
			env: map[string]any{
				"err_msg": nil,
				"tag":     "v1",
			},
			want: true,
		},
		{
			name: "missing numeric ordering fails closed",
			expr: "hardcoded_constants <= 0.20",
			env:  map[string]any{},
			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := EvaluateExpr(tc.expr, tc.env)
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.expr, err)
			}
			if got != tc.want {
				t.Fatalf("EvaluateExpr(%q) = %v, want %v", tc.expr, got, tc.want)
			}
		})
	}
}

func TestEvaluateExprErrors(t *testing.T) {
	badExprs := []string{
		"",
		"   ",
		"a = 1",
		"a & b",
		"a | b",
		"(a == 1",
		"a == 'unterminated",
		"a == 1 extra",
		"a == ",
		"123",
		"root_cause >= 5",
	}
	env := map[string]any{
		"a":          1,
		"b":          2,
		"root_cause": "code_bug",
	}
	for _, expr := range badExprs {
		if _, err := EvaluateExpr(expr, env); err == nil {
			t.Fatalf("expected error for invalid expression %q, got nil", expr)
		}
	}
}
