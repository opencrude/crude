package remotelink

import (
	"crypto/hkdf"
	"crypto/sha256"
	"strings"
)

// SASLength is the number of emoji that a person compares. Four is what
// people take in at one glance, so they compare the code instead of skipping
// it. Four symbols from a table of 64 carry 24 bits, more than the six digits
// of Bluetooth or the four characters of ZRTP. The handshake commitment
// leaves an attacker one guess per attempt, and a wrong guess shows on the
// owner's screen.
const SASLength = 4

// Emoji is one symbol of a short authentication string with its spoken name,
// for screens that cannot draw the symbol.
type Emoji struct {
	Symbol string
	Name   string
}

const sasBits = 6 * SASLength

// SAS is the short authentication string of one pairing handshake.
type SAS [SASLength]Emoji

// Symbols joins the symbols with spaces.
func (s SAS) Symbols() string {
	parts := make([]string, len(s))
	for i, e := range s {
		parts[i] = e.Symbol
	}
	return strings.Join(parts, " ")
}

// Names joins the spoken names with commas.
func (s SAS) Names() string {
	parts := make([]string, len(s))
	for i, e := range s {
		parts[i] = e.Name
	}
	return strings.Join(parts, ", ")
}

// emojiTable holds single code points with default emoji presentation, so
// every terminal and browser draws each one two cells wide without a
// variation selector.
var emojiTable = [64]Emoji{
	{"🐶", "Dog"}, {"🐱", "Cat"}, {"🦁", "Lion"}, {"🐴", "Horse"},
	{"🦄", "Unicorn"}, {"🐷", "Pig"}, {"🐘", "Elephant"}, {"🐰", "Rabbit"},
	{"🐼", "Panda"}, {"🐓", "Rooster"}, {"🐧", "Penguin"}, {"🐢", "Turtle"},
	{"🐟", "Fish"}, {"🐙", "Octopus"}, {"🦋", "Butterfly"}, {"🌷", "Tulip"},
	{"🌳", "Tree"}, {"🌵", "Cactus"}, {"🍄", "Mushroom"}, {"🌏", "Globe"},
	{"🌙", "Moon"}, {"⛄", "Snowman"}, {"🔥", "Fire"}, {"🍌", "Banana"},
	{"🍎", "Apple"}, {"🍓", "Strawberry"}, {"🌽", "Corn"}, {"🍕", "Pizza"},
	{"🎂", "Cake"}, {"🍩", "Doughnut"}, {"🍇", "Grapes"}, {"🍋", "Lemon"},
	{"🥕", "Carrot"}, {"🎩", "Hat"}, {"👓", "Glasses"}, {"🔧", "Wrench"},
	{"🎈", "Balloon"}, {"🎁", "Gift"}, {"📕", "Book"}, {"🔑", "Key"},
	{"🔨", "Hammer"}, {"📞", "Telephone"}, {"⚓", "Anchor"}, {"⌛", "Hourglass"},
	{"⏰", "Clock"}, {"🎸", "Guitar"}, {"🎺", "Trumpet"}, {"🔔", "Bell"},
	{"🚀", "Rocket"}, {"🚲", "Bicycle"}, {"🚗", "Car"}, {"🚂", "Train"},
	{"⛵", "Sailboat"}, {"⚽", "Football"}, {"🏀", "Basketball"}, {"🎲", "Dice"},
	{"🌈", "Rainbow"}, {"⭐", "Star"}, {"💡", "Light bulb"}, {"📌", "Pin"},
	{"🎧", "Headphones"}, {"🏠", "House"}, {"🍀", "Clover"}, {"🐝", "Bee"},
}

// HostEmoji is a visual aid for recognizing a host, not a pairing proof.
// Keep it stable across sessions. Only the full pin or the fresh code of a
// pairing authenticates the host.
func HostEmoji(fingerprint string) string {
	if len(fingerprint) != 32 {
		return ""
	}
	pin := strings.ToLower(fingerprint)
	if _, err := fingerprintEncoding.DecodeString(pin); err != nil {
		return ""
	}
	sum := sha256.Sum256([]byte("crude host identity v1\x00" + pin))
	var symbols [4]string
	for i := range symbols {
		symbols[i] = emojiTable[sum[i]&63].Symbol
	}
	return strings.Join(symbols[:], " ")
}

// deriveSAS turns the committed handshake values into emoji. Its input must
// hold only values that each side fixed before it saw the other side's
// secret contribution; see handshake.go.
func deriveSAS(input []byte) SAS {
	sum := sha256.Sum256(input)
	bits, err := hkdf.Key(sha256.New, sum[:], nil, "crude link sas v2", sasBits/8)
	if err != nil {
		panic(err) // fixed, valid HKDF length
	}
	var v uint64
	for _, b := range bits {
		v = v<<8 | uint64(b)
	}
	var sas SAS
	for i := range sas {
		sas[i] = emojiTable[(v>>(sasBits-6*(i+1)))&63]
	}
	return sas
}
