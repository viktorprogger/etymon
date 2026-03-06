package main

import (
    "fmt"
    "strings"
    "testing"
    "time"
)

func newInMemoryDBURI(t *testing.T) string {
    t.Helper()
    sanitized := strings.Map(func(r rune) rune {
        switch {
        case r >= 'a' && r <= 'z':
            return r
        case r >= 'A' && r <= 'Z':
            return r
        case r >= '0' && r <= '9':
            return r
        }
        return '_'
    }, t.Name())
    return fmt.Sprintf("file:%s_%d?mode=memory&cache=shared", sanitized, time.Now().UnixNano())
}
