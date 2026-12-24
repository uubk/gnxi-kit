package conf

import "slices"

// Image is the kind of software image a node needs. One release of the
// software comes as a switch image, which does not route, and a router
// image; each has commands the other lacks.
type Image int

const (
	// AnyImage marks a node both images have, and an image not known.
	AnyImage Image = iota
	SwitchImage
	RouterImage
)

var imageNames = map[Image]string{AnyImage: "any", SwitchImage: "switch", RouterImage: "router"}

func (i Image) String() string { return imageNames[i] }

// Images are the kinds of image a node can be marked with.
func Images() []Image { return []Image{SwitchImage, RouterImage} }

// OnImage marks a node, and the nodes below it, as one only that kind of
// image has.
func OnImage(img Image) Option { return func(n *Node) { n.Image = img } }

// Has reports whether a switch running img has the node: every node when
// the image is not known.
func (n *Node) Has(img Image) bool {
	return img == AnyImage || n.Image == AnyImage || n.Image == img
}

// Missing lists the paths of the nodes that tree sets and a switch running
// img lacks, the topmost of each subtree only.
func Missing(root *Node, tree Tree, img Image) []string {
	var out []string
	var walk func(n *Node, t Tree, path string)
	walk = func(n *Node, t Tree, path string) {
		for _, c := range n.Children {
			v, ok := t[c.Name]
			if !ok {
				continue
			}
			at := path + "/" + c.Name
			if !c.Has(img) {
				if !slices.Contains(out, at) {
					out = append(out, at)
				}
				continue
			}
			switch v := v.(type) {
			case Tree:
				walk(c, v, at)
			case []Tree:
				for _, e := range v {
					walk(c, e, at)
				}
			}
		}
	}
	walk(root, tree, "")
	return out
}
