package goai_test

// Sizes of the pinned published catalog. Update them together after the
// full-record regeneration check, regardless of when a live lookup test began.
const (
	publishedChatModels    = 1693
	publishedChatProviders = 43
	publishedChatAPIs      = 11

	publishedImageModels    = 88
	publishedImageProviders = 2
	publishedImageAPIs      = 3

	publishedClassifierModels    = 104
	publishedClassifierProviders = 10
	publishedClassifierAPIs      = 4

	publishedModelTotal = publishedChatModels + publishedImageModels + publishedClassifierModels
)
