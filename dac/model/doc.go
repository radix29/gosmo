// Package model reads and writes model.xml, the schema inside a DACPAC or
// BACPAC.
//
// A [Model] is the file as it is: a graph of elements, each with a type, a name,
// properties, relationships and annotations. [Read] keeps elements of types not
// known here, and [Model.Write] writes them back. What has no place in the graph
// at all, such as an unknown XML tag, makes Read fail: it could only be lost.
//
// [View] turns an element into a struct of its type, such as [Table], with the
// defaults the file leaves out. The structs are also the list of what is known:
// View refuses an element that holds more, and [Model.Check] reports every such
// element of a model.
//
// It needs no server and imports only the standard library.
package model
