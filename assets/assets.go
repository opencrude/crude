// Package assets holds the brand images that the program itself needs.
package assets

import "embed"

// IconPNG is the 512 by 512 application icon. Desktop notifications show it
// as the sender's picture.
//
//go:embed crude-icon-512.png
var IconPNG []byte

// IconSVG is the application icon as a scalable picture. The browser client
// uses it as the page icon.
//
//go:embed crude-icon.svg
var IconSVG []byte

// Desktop contains the per-user files needed even by a standalone binary.
// Never load a font or icon from the folder a file manager asked us to open.
//
//go:embed crude-icon.ico fonts/CrudeRTL-*.ttf fonts/LICENSE-DejaVu fonts/LICENSE-Lobe-Icons fonts/LICENSE-Vazir-Code
var Desktop embed.FS
