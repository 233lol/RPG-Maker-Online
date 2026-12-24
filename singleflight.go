package main

import "rpgmaker-online/internal/singleflight"

// flightGroup is the runtime's name for the generic single-flight helper.
type flightGroup[T any] = singleflight.Group[T]
