package gatewayapi

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

func testListenerSet(namespace, name string, created time.Time) gatewayv1.ListenerSet {
	return gatewayv1.ListenerSet{
		Namespace:         namespace,
		Name:              name,
		CreationTimestamp: metav1.NewTime(created),
	}
}

func listenerSetKeys(sets []gatewayv1.ListenerSet) []string {
	keys := make([]string, 0, len(sets))
	for _, ls := range sets {
		keys = append(keys, ls.Namespace+"/"+ls.Name)
	}
	return keys
}

func TestSortListenerSetsByPrecedence(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	t.Run("creation timestamp, then namespace, then name", func(t *testing.T) {
		in := []gatewayv1.ListenerSet{
			testListenerSet("b", "x", t0),
			testListenerSet("a", "z", t0),
			testListenerSet("a", "y", t0),
			testListenerSet("z", "old", t0.Add(-time.Hour)),
			testListenerSet("a", "new", t0.Add(time.Hour)),
		}
		got := SortListenerSetsByPrecedence(in)
		assert.Equal(t, []string{"z/old", "a/y", "a/z", "b/x", "a/new"}, listenerSetKeys(got))
	})

	t.Run("does not mutate the input", func(t *testing.T) {
		in := []gatewayv1.ListenerSet{
			testListenerSet("b", "x", t0),
			testListenerSet("a", "y", t0),
		}
		got := SortListenerSetsByPrecedence(in)
		assert.Equal(t, []string{"a/y", "b/x"}, listenerSetKeys(got))
		assert.Equal(t, []string{"b/x", "a/y"}, listenerSetKeys(in))
	})

	t.Run("the input order does not matter", func(t *testing.T) {
		a := testListenerSet("a", "y", t0)
		b := testListenerSet("b", "x", t0)
		assert.Equal(t,
			listenerSetKeys(SortListenerSetsByPrecedence([]gatewayv1.ListenerSet{a, b})),
			listenerSetKeys(SortListenerSetsByPrecedence([]gatewayv1.ListenerSet{b, a})),
		)
	})

	t.Run("empty input", func(t *testing.T) {
		assert.Empty(t, SortListenerSetsByPrecedence(nil))
	})
}
