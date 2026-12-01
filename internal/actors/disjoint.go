package actors

// disjointSet is a union-find over dense indexes. It is shared by the actor
// name grouping and the identity reconcile passes.
type disjointSet struct {
	parent []int
}

func newDisjointSet(capacity int) *disjointSet {
	return &disjointSet{parent: make([]int, 0, capacity)}
}

// add registers a new element and returns its index.
func (d *disjointSet) add() int {
	index := len(d.parent)
	d.parent = append(d.parent, index)
	return index
}

// find returns the group root for i and compresses the path.
func (d *disjointSet) find(i int) int {
	if d.parent[i] != i {
		d.parent[i] = d.find(d.parent[i])
	}
	return d.parent[i]
}

// union merges the group of b into the group of a.
func (d *disjointSet) union(a, b int) {
	if ra, rb := d.find(a), d.find(b); ra != rb {
		d.parent[rb] = ra
	}
}
