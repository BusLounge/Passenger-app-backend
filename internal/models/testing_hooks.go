package models

// Test hooks: the tests live in test/, outside this package, so the few private
// pieces they check are exposed here. Do not use these outside tests.

func SplitAndTrimForTest(s, delimiter string) []string { return splitAndTrim(s, delimiter) }
