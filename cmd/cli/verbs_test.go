package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestVerb_Short(t *testing.T) {
	t.Run("every verb has a help line", func(t *testing.T) {
		for _, v := range Verbs {
			assert.NotEmpty(t, v.Short(), v)
		}
	})
	t.Run("a word that is no verb has none", func(t *testing.T) {
		assert.Empty(t, Verb("frobnicate").Short())
	})
}

func TestVerb_Past(t *testing.T) {
	t.Run("the past tense of the verb", func(t *testing.T) {
		assert.Equal(t, "deleted", Delete.Past())
		assert.Equal(t, "copied", Copy.Past())
	})
}

func TestVerb_Group(t *testing.T) {
	t.Run("every verb is in exactly the group of its kind, in the order of Verbs", func(t *testing.T) {
		var order []Verb
		for _, g := range Groups {
			order = append(order, g.Verbs...)
			for _, v := range g.Verbs {
				assert.Equal(t, g.ID, v.Group(), v)
			}
		}
		assert.Equal(t, Verbs, order)
	})
	t.Run("a word that is no verb has no group", func(t *testing.T) {
		assert.Empty(t, Verb("query").Group())
	})
}

func TestVerb_Direct(t *testing.T) {
	t.Run("only the workflow steps are direct", func(t *testing.T) {
		var direct []Verb
		for _, v := range Verbs {
			if v.Direct() {
				direct = append(direct, v)
			}
		}
		assert.Equal(t, []Verb{Index, Search, Replace}, direct)
	})
}
