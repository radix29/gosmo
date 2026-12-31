// Package dacpac reads and writes the container of a DACPAC or BACPAC: the zip,
// its fixed parts, the checksum of the model and the files of table rows. What
// is inside model.xml and inside a file of rows is for other packages.
//
// It needs no server and imports only the standard library.
//
// A package may come from anywhere, so [Open] refuses one whose parts overlap,
// repeat or leave the archive, and [Limits] bounds what is read into memory.
// Nothing here writes a part to disk under a name taken from the package.
package dacpac
