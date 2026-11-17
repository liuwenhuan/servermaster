//go:build race

package gui

// raceOn is true under -race, where the software rasteriser behind ui.Tester is about ten times slower.
const raceOn = true
