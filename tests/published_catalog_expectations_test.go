package goai_test

// Sizes of the pinned published catalog. Update them together after the
// full-record regeneration check, regardless of when a live lookup test began.
const (
	publishedChatModels    = 1666
	publishedChatProviders = 42
	publishedChatAPIs      = 10

	publishedImageModels    = 75
	publishedImageProviders = 2
	publishedImageAPIs      = 3

	publishedClassifierModels    = 104
	publishedClassifierProviders = 10
	publishedClassifierAPIs      = 4

	publishedModelTotal = publishedChatModels + publishedImageModels + publishedClassifierModels
)
