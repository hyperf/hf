package orm

import (
	"database/sql/driver"
	"errors"

	"github.com/hyperf/hf/codec/json"
)

// JSON binds a typed JSON document through database/sql. Valid is false
// for SQL NULL. A JSON null document uses Valid=true and a nullable T.
type JSON[T any] struct {
	Data  T
	Valid bool
}

func (j *JSON[T]) Scan(src any) error {
	*j = JSON[T]{}
	var raw []byte
	switch v := src.(type) {
	case nil:
		return nil
	case []byte:
		raw = v
	case string:
		raw = []byte(v)
	default:
		return errors.New("orm: expected a JSON document")
	}
	value, err := json.Decode[T](raw)
	if err != nil {
		return err
	}
	j.Data, j.Valid = value, true
	return nil
}

func (j JSON[T]) Value() (driver.Value, error) {
	if !j.Valid {
		return nil, nil
	}
	b, err := json.Encode(j.Data)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}
