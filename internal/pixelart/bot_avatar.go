package pixelart

import "github.com/egoist/mygo/ui"

// botShapes holds the built-in bot avatars as 9x9 cells: '#' is the body,
// '+' a lighter part, '-' a darker part, 'o' an eye or a mouth, and 'O' one
// on a lighter part.
var botShapes = map[string][9]string{
	"robot": {
		"....+....",
		"....-....",
		".#######.",
		".#o###o#.",
		"-#o###o#-",
		".#######.",
		".#+++++#.",
		".#######.",
		"..--.--..",
	},
	"cat": {
		".#.....#.",
		".##...##.",
		".#######.",
		"##o###o##",
		"#########",
		"+###-###+",
		"###o#o###",
		".#######.",
		"..#####..",
	},
	"ghost": {
		"..#####..",
		".#######.",
		"###o#o###",
		"###o#o###",
		"#########",
		"####o####",
		"#########",
		"#########",
		"##.###.##",
	},
	"sprout": {
		".++...++.",
		"+++++.+++",
		".+++++++.",
		"....-....",
		"..#####..",
		".#o###o#.",
		".#######.",
		".###o###.",
		"..#####..",
	},
	"rocket": {
		"....+....",
		"...+++...",
		"..#####..",
		"..#o#o#..",
		"..#####..",
		".-#####-.",
		"--#####--",
		"-..---..-",
		"....+....",
	},
	"bear": {
		".##...##.",
		"####.####",
		".#######.",
		"##o###o##",
		"#########",
		"###+++###",
		"###+O+###",
		".##+++##.",
		"..#####..",
	},
	"fox": {
		"#.......#",
		"##.....##",
		"#########",
		"##o###o##",
		"#########",
		"++#####++",
		".++###++.",
		"..++O++..",
		"....+....",
	},
	"owl": {
		"#.......#",
		"#########",
		"#+++#+++#",
		"#+O+#+O+#",
		"#+++-+++#",
		"####-####",
		"#-#-#-#-#",
		".#######.",
		"..-...-..",
	},
	"alien": {
		"+.......+",
		".-.....-.",
		"..#####..",
		".#######.",
		"#oo###oo#",
		"#ooo#ooo#",
		".#######.",
		"..##o##..",
		"...###...",
	},
	"mushroom": {
		"..#####..",
		".##+###+.",
		"####+####",
		"#+#####+#",
		"#########",
		"..+++++..",
		"..O+++O..",
		"..+++++..",
		"...+++...",
	},
	"octopus": {
		"..#####..",
		".#######.",
		"#########",
		"##o###o##",
		"#########",
		".#######.",
		"#-#-#-#-#",
		"#.#.#.#.#",
		"..#...#..",
	},
	"star": {
		"....#....",
		"...###...",
		"#########",
		".##o#o##.",
		"..#####..",
		"..##o##..",
		".#######.",
		".###.###.",
		".#.....#.",
	},
}

// botInks is each avatar color's body, for light and dark surfaces.
var botInks = map[string][2]ui.Color{
	"blue":   {ui.Hex("#2f6fe4"), ui.Hex("#6ea3ff")},
	"violet": {ui.Hex("#7a4fe0"), ui.Hex("#a78bfa")},
	"pink":   {ui.Hex("#d6409f"), ui.Hex("#f27cc4")},
	"red":    {ui.Hex("#d93a3f"), ui.Hex("#ff7a78")},
	"orange": {ui.Hex("#e0662a"), ui.Hex("#ff9a5c")},
	"amber":  {ui.Hex("#c78a08"), ui.Hex("#f5c04a")},
	"green":  {ui.Hex("#2f9a4f"), ui.Hex("#63cf7e")},
	"teal":   {ui.Hex("#12908a"), ui.Hex("#45cbbf")},
	"cyan":   {ui.Hex("#1390b8"), ui.Hex("#54c6ea")},
	"slate":  {ui.Hex("#5b6675"), ui.Hex("#a1adbd")},
}

// BotInk returns an avatar color as it is drawn on a light or dark surface.
func BotInk(color string, dark bool) ui.Color {
	ink, ok := botInks[color]
	if !ok {
		ink = botInks["blue"]
	}
	if dark {
		return ink[1]
	}
	return ink[0]
}

// HasBotShape reports whether there is a drawing for shape.
func HasBotShape(shape string) bool {
	_, ok := botShapes[shape]
	return ok
}
