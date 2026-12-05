package goai_test

// Sizes of the pinned published catalog. Update them together after the
// full-record regeneration check, regardless of when a live lookup test began.
const (
	publishedChatModels    = 1701
	publishedChatProviders = 42
	publishedChatAPIs      = 10

	publishedImageModels    = 75 // v1.8.0
	publishedImageProviders = 2
	publishedImageAPIs      = 3

	publishedClassifierModels    = 83
	publishedClassifierProviders = 7
	publishedClassifierAPIs      = 3

	publishedModelTotal = publishedChatModels + publishedImageModels + publishedClassifierModels
)
