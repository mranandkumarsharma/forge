package output

import "testing"

func TestPlain(t *testing.T) {
	for in, want := range map[string]string{
		"\x1b[1;32mok\x1b[0m\n": "ok\n",
		"\x1b]0;title\x07a\x1b]8;;http://x\x1b\\link\x1b]8;;\x1b\\": "alink",
		"\x1bcafter reset":                "after reset",
		"\x1bP+q\x1b\\dcs":                "dcs",
		"\x1b[>4;2mkeys\x1b(B":            "keys",
		"10%\r50%\r100%\r\ndone":          "10%\n50%\n100%\ndone",
		"bell\x07 back\x08space\ttab é ✓": "bell backspace\ttab é ✓",
		"cut \x1b[3":                      "cut [3",
	} {
		if got := Plain(in); got != want {
			t.Errorf("Plain(%q) = %q, want %q", in, got, want)
		}
	}
}
