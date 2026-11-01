package main

import (
	"errors"
	"os"
	"testing"
)

// TestMain отключает запасные источники Кинозала: проверки не ходят в сеть.
// Тест, которому источник нужен, подменяет его сам и возвращает на место.
func TestMain(m *testing.M) {
	off := errors.New("кинозал отключён в тестах")
	top24KinozalSource = func(*Comp) ([]rutorItem, error) { return nil, off }
	topcatKinozalSource = func(*Comp, int) ([]rutorItem, error) { return nil, off }
	popularKinozalSource = func(*Comp, int, int) ([]rutorItem, error) { return nil, off }
	subsKinozalSource = func(*Comp, string) ([]rutorItem, error) { return nil, off }
	boostRestartPause = 0
	os.Exit(m.Run())
}
