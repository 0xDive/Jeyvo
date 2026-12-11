package app

import "github.com/0xDive/jeyvo/internal/capturestore"

func publishedCaptureSourcePath(stem string, partIndex int, ext string) string {
	return capturestore.PublishedSourcePath(stem, partIndex, ext)
}
func publishedCaptureTSPath(stem string, partIndex int) string {
	return capturestore.PublishedTSPath(stem, partIndex)
}
func captureSourceExtension(path string) string {
	return capturestore.SourceExtension(path)
}
func publishCommittedCaptureSource(stem string, partIndex int, pendingPath string) (string, error) {
	return capturestore.PublishCommittedSource(stem, partIndex, pendingPath)
}
func publishCommittedCaptureTS(stem string, partIndex int, pendingPath string) (string, error) {
	return capturestore.PublishCommittedTS(stem, partIndex, pendingPath)
}
func verifiedPublishedSource(stem string, partIndex int, part Part) (Part, bool) {
	if part.Bytes <= 0 || !capturestore.IsPublishedSource(stem, partIndex, part.Path) {
		return Part{}, false
	}
	part.Path = capturestore.PublishedSourcePath(stem, partIndex, capturestore.SourceExtension(part.Path))
	return part, true
}
