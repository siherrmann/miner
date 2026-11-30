package ents

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFold(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"lower case", "Kündigung", "kuendigung"},
		{"an umlaut and its spelled out form are one key", "Kuendigung", "kuendigung"},
		{"sharp s is spelled out", "Straße", "strasse"},
		{"other accents are dropped", "Café crème", "cafe creme"},
		{"punctuation runs are one space", "a--b,,  c", "a b c"},
		{"compounds are not split", "Kündigungsschutz", "kuendigungsschutz"},
		{"code and law marks are kept", "C++ und C# nach §5 my_var", "c++ und c# nach §5 my_var"},
		{"compatibility forms are normalized", "ﬁle", "file"},
		{"only punctuation is empty", " -- ", ""},
		{"a byte that is not UTF-8 separates and the text next to it is normalized", "ab\xf7ſ", "ab s"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, Fold(c.in))
		})
	}
}

func FuzzFold(f *testing.F) {
	for _, s := range []string{"Kündigung", "Café crème", "a--b,,  c", "ﬁle", " -- "} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		out := Fold(s)
		assert.Equal(t, out, strings.TrimSpace(out))
		assert.NotContains(t, out, "  ")
		assert.Equal(t, out, Fold(out), "folding is idempotent")
	})
}

func TestConceptName(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"folds the spelling", "Die Kündigung", "kuendigung"},
		{"an English article is dropped", "the Retrieval Index", "retrieval index"},
		{"a lone article is kept", "Die", "die"},
		{"fewer than two letters is no entity", "A1", ""},
		{"only digits is no entity", "2024", ""},
		{"more than six words is no entity", "one two three four five six seven", ""},
		{"six words are fine", "one two three four five six", "one two three four five six"},
		{"empty is no entity", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, conceptName(c.in))
		})
	}
}

func TestConceptKey(t *testing.T) {
	t.Run("is the concept class and the name", func(t *testing.T) {
		assert.Equal(t, "c:kuendigung", ConceptKey("die Kündigung"))
	})
	t.Run("no name is no key", func(t *testing.T) {
		assert.Equal(t, "", ConceptKey("42"))
	})
}

func TestSectionKey(t *testing.T) {
	t.Run("is the section class and the title path", func(t *testing.T) {
		assert.Equal(t, "sec:handbook > install", sectionKey("handbook > install"))
	})
}

func TestSplitKey(t *testing.T) {
	cases := []struct{ name, key, class, rest string }{
		{"splits at the first colon", "sym:func:Alpha", "sym", "func:Alpha"},
		{"a key without colon is all class", "plain", "plain", ""},
		{"an empty class", ":x", "", "x"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			class, rest := SplitKey(c.key)
			assert.Equal(t, c.class, class)
			assert.Equal(t, c.rest, rest)
		})
	}
}

func TestAliases_Canon(t *testing.T) {
	a := Aliases{"c:kfz": "c:auto", "c:self": "c:self"}
	t.Run("an alias is replaced by its canonical key", func(t *testing.T) {
		assert.Equal(t, "c:auto", a.Canon("c:kfz"))
	})
	t.Run("a key without alias is its own canon", func(t *testing.T) {
		assert.Equal(t, "c:other", a.Canon("c:other"))
		assert.Equal(t, "c:self", a.Canon("c:self"))
	})
	t.Run("a nil table changes nothing", func(t *testing.T) {
		assert.Equal(t, "c:kfz", Aliases(nil).Canon("c:kfz"))
	})
}
