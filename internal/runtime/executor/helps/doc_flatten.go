package helps

import "github.com/MoeForge/moego/ojson"

// FlattenDocEdits folds every pending edit on doc into one flat document
// text. Reading an edited container through Doc.Get builds that container's
// text anew on each call, so a run of read-mostly passes over a large
// request (for example several walks of "messages") copies the request once
// per pass. Flattening first lets those passes read members in place. The
// document content is unchanged.
func FlattenDocEdits(doc *ojson.Doc) {
	if doc == nil || doc.Len() == 0 {
		return
	}
	// A query path makes Doc.Get read the flattened text and keep it as the
	// new base of doc.
	_ = doc.Get("@this")
}
