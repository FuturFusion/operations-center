package image

// Statistics holds the number of stored Incus images and image sources.
type Statistics struct {
	// Images by the name of their source. The name is empty for images without
	// a source.
	Images map[string]int

	Sources int
}
