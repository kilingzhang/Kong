package pixelart

import s "github.com/egoist/mygo/style"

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
var botInks = map[string][2]s.Color{
	"blue":   {s.Hex("#2f6fe4"), s.Hex("#6ea3ff")},
	"violet": {s.Hex("#7a4fe0"), s.Hex("#a78bfa")},
	"pink":   {s.Hex("#d6409f"), s.Hex("#f27cc4")},
	"red":    {s.Hex("#d93a3f"), s.Hex("#ff7a78")},
	"orange": {s.Hex("#e0662a"), s.Hex("#ff9a5c")},
	"amber":  {s.Hex("#c78a08"), s.Hex("#f5c04a")},
	"green":  {s.Hex("#2f9a4f"), s.Hex("#63cf7e")},
	"teal":   {s.Hex("#12908a"), s.Hex("#45cbbf")},
	"cyan":   {s.Hex("#1390b8"), s.Hex("#54c6ea")},
	"slate":  {s.Hex("#5b6675"), s.Hex("#a1adbd")},
}

// BotInk returns an avatar color as it is drawn on a light or dark surface.
func BotInk(color string, dark bool) s.Color {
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
