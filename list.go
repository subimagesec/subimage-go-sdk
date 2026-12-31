package subimage

import (
	"context"
	"errors"
	"iter"
	"reflect"
)

// Page is one page of a list.
type Page[T any] struct {
	Items []T `json:"items"`
	// Total is how many items the whole list has. It's -1 if Subimage doesn't say.
	Total int `json:"total_count"`
}

func (p *Page[T]) page() *Page[T] { return p }

// pageOf is a pointer to a [Page], or to a type that embeds one.
type pageOf[P, T any] interface {
	*P
	page() *Page[T]
}

// Collect reads a list to its end. It returns no items if a page fails.
func Collect[T any](list iter.Seq2[T, error]) ([]T, error) {
	var items []T
	for item, err := range list {
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

// readPage calls an operation that returns a page.
func readPage[P, T any, Pointer pageOf[P, T]](ctx context.Context, s *sender, op operation, options []RequestOption) (*P, error) {
	result := Pointer(new(P))
	result.page().Total = -1
	op.isAnswer = func([]byte) bool { return result.page().Items != nil }
	if err := s.do(ctx, op, nil, result, options); err != nil {
		return nil, err
	}
	return result, nil
}

// wholeList is readPage for a list that has no pages yet.
func wholeList[P, T any, Pointer pageOf[P, T]](ctx context.Context, s *sender, op operation, options []RequestOption) (*P, error) {
	result, err := readPage[P, T, Pointer](ctx, s, op, options)
	if err == nil {
		page := Pointer(result).page()
		page.Total = len(page.Items)
	}
	return result, err
}

func onePage[P, T any, Pointer pageOf[P, T]](read func() (Pointer, error)) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		page, err := read()
		if err != nil {
			yield(*new(T), err)
			return
		}
		page.page().each(yield)
	}
}

// each returns false if the caller has enough.
func (p *Page[T]) each(yield func(T, error) bool) bool {
	for _, item := range p.Items {
		if !yield(item, nil) {
			return false
		}
	}
	return true
}

type offsetParams[Params any] interface {
	*Params
	offsets() (limit, offset *int)
}

// byOffset reads every page from the one that params asks for. Without a limit in params,
// a page has as many items as Subimage allows, which is longest.
func byOffset[Params any, In offsetParams[Params], P, T any, Pointer pageOf[P, T]](params In, longest int, read func(In) (Pointer, error)) iter.Seq2[T, error] {
	first := copyOf(params)
	return func(yield func(T, error) bool) {
		next := first
		limit, offset := In(&next).offsets()
		if *limit == 0 {
			*limit = longest
		}
		for {
			result, err := read(&next)
			if err != nil {
				yield(*new(T), err)
				return
			}
			page := result.page()
			if !page.each(yield) {
				return
			}
			*offset += len(page.Items)
			// A page can be shorter than the limit without being the last one.
			if len(page.Items) == 0 || page.Total >= 0 && *offset >= page.Total {
				return
			}
		}
	}
}

type cursorParams[Params any] interface {
	*Params
	position() (limit *int, cursor *string)
}

// byCursor is byOffset for a list where each page says where the next one starts.
func byCursor[Params any, In cursorParams[Params], P, T any, Pointer interface {
	pageOf[P, T]
	next() *string
}](params In, longest int, read func(In) (Pointer, error)) iter.Seq2[T, error] {
	first := copyOf(params)
	return func(yield func(T, error) bool) {
		next := first
		limit, cursor := In(&next).position()
		if *limit == 0 {
			*limit = longest
		}
		seen := map[string]bool{*cursor: true}
		for {
			result, err := read(&next)
			if err != nil {
				yield(*new(T), err)
				return
			}
			// An empty page isn't always the last one.
			if !result.page().each(yield) || result.next() == nil || *result.next() == "" {
				return
			}
			*cursor = *result.next()
			if seen[*cursor] {
				yield(*new(T), errors.New("subimage: the list doesn't end, because a page leads back to an earlier one"))
				return
			}
			seen[*cursor] = true
		}
	}
}

// copyOf copies parameters, so that the caller can change theirs while a list is read.
func copyOf[T any](params *T) T {
	if params == nil {
		return *new(T)
	}
	copied := *params
	for _, field := range reflect.ValueOf(&copied).Elem().Fields() {
		switch {
		case field.Kind() == reflect.Slice:
			field.Set(reflect.AppendSlice(reflect.Zero(field.Type()), field))
		case field.Kind() == reflect.Pointer && !field.IsNil():
			value := reflect.New(field.Type().Elem())
			value.Elem().Set(field.Elem())
			field.Set(value)
		}
	}
	return copied
}
