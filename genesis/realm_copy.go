package genesis

import (
	"reflect"

	"github.com/origin-realm/origin/proto/spec"
)

// cloneRealm copies only an already admitted owner's declarations. This is
// private: copying grants no admission authority and invokes no reader or
// membership gate.
func cloneRealm(realm spec.Realm) spec.Realm {
	return cloneDeclaration(reflect.ValueOf(realm)).Interface().(spec.Realm)
}

// Realm declarations contain exported structures, pointers, slices, maps and
// scalar leaves. Copy their structure directly, preserving nil versus empty and
// exact RawMessage bytes; a wire round trip would judge new input again.
func cloneDeclaration(value reflect.Value) reflect.Value {
	switch value.Kind() {
	case reflect.Pointer:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		owned := reflect.New(value.Type().Elem())
		owned.Elem().Set(cloneDeclaration(value.Elem()))
		return owned
	case reflect.Interface:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		owned := reflect.New(value.Type()).Elem()
		owned.Set(cloneDeclaration(value.Elem()))
		return owned
	case reflect.Struct:
		owned := reflect.New(value.Type()).Elem()
		for i := 0; i < value.NumField(); i++ {
			owned.Field(i).Set(cloneDeclaration(value.Field(i)))
		}
		return owned
	case reflect.Slice:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		owned := reflect.MakeSlice(value.Type(), value.Len(), value.Len())
		for i := 0; i < value.Len(); i++ {
			owned.Index(i).Set(cloneDeclaration(value.Index(i)))
		}
		return owned
	case reflect.Map:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		owned := reflect.MakeMapWithSize(value.Type(), value.Len())
		iter := value.MapRange()
		for iter.Next() {
			owned.SetMapIndex(iter.Key(), cloneDeclaration(iter.Value()))
		}
		return owned
	default:
		return value
	}
}
