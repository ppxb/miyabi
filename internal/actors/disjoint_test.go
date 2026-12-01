package actors

import "testing"

func TestDisjointSetGroupsTransitively(t *testing.T) {
	set := newDisjointSet(4)
	a, b, c, d := set.add(), set.add(), set.add(), set.add()
	set.union(a, b)
	set.union(b, c)
	if root := set.find(a); set.find(b) != root || set.find(c) != root || set.find(d) == root {
		t.Fatalf("groups = %d %d %d %d", set.find(a), set.find(b), set.find(c), set.find(d))
	}
}

func TestDisjointSetKeepsTheFirstRoot(t *testing.T) {
	set := newDisjointSet(2)
	a, b := set.add(), set.add()
	set.union(a, b)
	if set.find(b) != a {
		t.Fatalf("find(b) = %d, want %d", set.find(b), a)
	}
}

func TestDisjointSetCompressesAfterReparenting(t *testing.T) {
	set := newDisjointSet(3)
	a, b, c := set.add(), set.add(), set.add()
	set.union(a, b)
	set.union(c, a)
	if got := set.find(b); got != c {
		t.Fatalf("find(b) = %d, want %d", got, c)
	}
}
