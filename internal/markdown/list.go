package markdown

import "strconv"

// ListItem reads line as a list item: "- x", "  * x", "3. x", "- [ ] x".
// It reports how many characters of the line are its marker (indent, marker,
// task box and the space after them) and the marker the next item starts
// with: the same bullet, the next number, an unticked box. n is 0 when line
// is not a list item.
//
// Unlike the parser it accepts an item with nothing after its marker, which
// is what Enter on an empty item needs to see.
func ListItem(line []rune) (n int, next string) {
	indent := leadingSpaces(line)
	rest := line[indent:]
	if isRule(rest) {
		return 0, "" // "* * *" is a rule, not three bullets
	}

	var marker string
	if len(rest) >= 2 && (rest[0] == '-' || rest[0] == '*' || rest[0] == '+') && rest[1] == ' ' {
		n, marker = 2, string(rest[:2])
	} else {
		d := 0
		for d < len(rest) && d < 9 && rest[d] >= '0' && rest[d] <= '9' {
			d++
		}
		if d == 0 || d+1 >= len(rest) || (rest[d] != '.' && rest[d] != ')') || rest[d+1] != ' ' {
			return 0, ""
		}
		num, _ := strconv.Atoi(string(rest[:d]))
		n, marker = d+2, strconv.Itoa(num+1)+string(rest[d:d+2])
	}

	next = string(line[:indent]) + marker
	if t := taskBox(rest[n:]); t > 0 {
		n += t
		next += "[ ] " // a ticked item is followed by one still to do
	}
	return indent + n, next
}
