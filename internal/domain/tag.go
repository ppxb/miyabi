package domain

// TagOption is one selectable tag within a JavDB category.
type TagOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// TagCategory groups tags for the category browser.
type TagCategory struct {
	ID   string      `json:"id"`
	Name string      `json:"name"`
	Tags []TagOption `json:"tags"`
}
