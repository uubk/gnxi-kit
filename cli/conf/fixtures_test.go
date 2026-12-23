package conf

import (
	"fmt"
	"strings"
)

// The types of a switch whose ports are unit/slot/port, for the grammars of
// the tests.
const (
	testPortParts = 3
	testPortLimit = 999
)

var (
	Port = Numbered("port", `string { pattern '[0-9]{1,3}/[0-9]{1,3}/[0-9]{1,3}'; }`, testPortParts, testPortLimit)

	testInterfaceKinds = map[string]*Type{
		"ethernet":   Port,
		"loopback":   Uint(1, 255),
		"management": Uint(1, 255),
		"tunnel":     Uint(1, 255),
		"ve":         Uint(1, 4095),
	}

	Interface = Phrase("interface-ref",
		`string { pattern '(ethernet [0-9]{1,3}/[0-9]{1,3}/[0-9]{1,3})|((loopback|management|tunnel|ve) [0-9]+)'; }`,
		2, func(w []string) (string, error) {
			id, ok := testInterfaceKinds[w[0]]
			if !ok {
				return "", fmt.Errorf("%q is not an interface", strings.Join(w, " "))
			}
			v, err := id.parse(w[1:])
			if err != nil {
				return "", err
			}
			return w[0] + " " + v, nil
		})
)

func testPorts(keyword string) KeywordRanges {
	return KeywordRanges{Parts: testPortParts, Limit: testPortLimit, Keywords: []string{"ethe", "ethernet"}, Print: keyword, To: "to"}
}

func Ports(keyword string) Option { return Ranged(testPorts(keyword)) }
