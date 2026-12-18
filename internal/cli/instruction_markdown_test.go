package cli

import (
	"maps"
	"strings"
	"testing"
)

func TestGeneratedInstructionsRoundTrip(t *testing.T) {
	const common = "Common guidance.\n"
	const implementation = "Implementation guidance.\n\nSecond paragraph.\n"
	sections := map[string]instructionSection{
		"":       {Applied: common},
		"実装":     {Applied: implementation},
		"review": {Applied: ""},
		"old":    {Applied: "An inactive role.\n"},
	}
	document := renderInstructions(sections, []string{"", "実装", "review"})
	const wantDocument = `<!-- skill-changer:generated-v1 -->

<!-- skill-changer:common -->
Common guidance.
<!-- skill-changer:end -->

<!-- skill-changer:role 5a6f6KOF -->
Implementation guidance.

Second paragraph.
<!-- skill-changer:end -->

<!-- skill-changer:role cmV2aWV3 -->
<!-- skill-changer:end -->
`
	if document != wantDocument {
		t.Fatalf("rendered instructions = %q, want %q", document, wantDocument)
	}
	document += "\nLocal note outside a section."
	got, err := parseInstructions(document)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"":       common + "\nLocal note outside a section.\n",
		"実装":     implementation,
		"review": "",
	}
	if !maps.Equal(got, want) {
		t.Fatalf("sections = %q, want %q", got, want)
	}
}

func TestParseInstructionsRejectsMalformedSections(t *testing.T) {
	const common = commonMarker + "\n" + endMarker + "\n"
	for _, tc := range []struct{ name, body, message string }{
		{"unexpected end", endMarker, "unexpected end of instruction section"},
		{"empty role name", roleMarker + markerSuffix, "invalid role section marker"},
		{"nested common", commonMarker + "\n" + common, "nested instruction sections"},
		{"duplicate common", common + common, "duplicate instruction section"},
		{"missing end", commonMarker, "unterminated instruction section"},
		{"malformed role name", roleMarker + "??? -->", "invalid role section marker"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseInstructions(generatedHeader + "\n" + tc.body)
			if err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("parse error = %v, want %q", err, tc.message)
			}
		})
	}
}

func TestUnexpectedSectionIncludesUnnamedCommonSection(t *testing.T) {
	sections := map[string]string{"": "Common", "review": "Review", "audit": "Audit"}
	known := make(map[string]instructionSection)
	for _, want := range []string{"", "audit", "review"} {
		if got, ok := unexpectedSection(sections, known); !ok || got != want {
			t.Fatalf("unexpected section = %q, found = %t, want %q", got, ok, want)
		}
		known[want] = instructionSection{}
	}
	if name, ok := unexpectedSection(sections, known); ok {
		t.Fatalf("reported known section %q", name)
	}
}

func TestNormalizeMarkdown(t *testing.T) {
	for _, tc := range []struct{ name, input, want string }{
		{"empty", "", ""},
		{"BOM and CRLF", "\ufeff# Header\r\n\r\n日本語", "# Header\n\n日本語\n"},
		{"existing final newline", "# Header\n", "# Header\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeMarkdown("guide.md", []byte(tc.input))
			if err != nil || got != tc.want {
				t.Fatalf("normalized text = %q (%v), want %q", got, err, tc.want)
			}
		})
	}
	for _, input := range []string{"\xff", "text\x00"} {
		if _, err := normalizeMarkdown("guide.md", []byte(input)); err == nil || err.Error() != "guide.md: instructions must be UTF-8 text" {
			t.Errorf("normalize %q: unexpected error %v", input, err)
		}
	}
}
