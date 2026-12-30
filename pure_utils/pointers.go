package pure_utils

func PtrValueOrDefault[T any](ptr *T, defaultValue T) T {
	if ptr != nil {
		return *ptr
	}
	return defaultValue
}

func PtrSliceValueOrDefault[T any](ptr *[]T, defaultValue []T) []T {
	if ptr != nil {
		return *ptr
	}
	return defaultValue
}

// NilIfZero returns nil for the zero value of T, else a pointer to v. Given to
// a query, nil is written as SQL NULL.
func NilIfZero[T comparable](v T) *T {
	var zero T
	if v == zero {
		return nil
	}
	return &v
}
