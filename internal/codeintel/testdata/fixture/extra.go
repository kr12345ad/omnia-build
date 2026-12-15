package service

// Extra is declared in a sibling file.
type Extra struct {
	Limit int
}

func extraHelper() int {
	return maxRetries // BODY_SECRET_extrahelper
}
