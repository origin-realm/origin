// Package resident binds one host-authorized perception and one closed set of
// host-authored actions to an oracle choice and, only after durable host
// checkpoints, to the existing resident SubmissionChannel.
//
// The package records host attempt evidence. Its records are not canonical
// world history, resident memory, or proof of an oracle's reasoning. It never
// advances a Runtime and verification replay never calls it.
package resident
