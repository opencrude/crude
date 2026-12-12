package notebookview

// The symbol tables of the LaTeX converter.

// texSymbol is the text and class of a symbol command.
type texSymbol struct {
	text   string
	class  mathClass
	limits bool
}

func symOrd(text string) texSymbol { return texSymbol{text: text, class: mathOrd} }
func symBin(text string) texSymbol { return texSymbol{text: text, class: mathBin} }
func symRel(text string) texSymbol { return texSymbol{text: text, class: mathRel} }
func symOp(text string) texSymbol  { return texSymbol{text: text, class: mathOp, limits: true} }

// texSymbols maps symbol commands to their text.
var texSymbols = map[string]texSymbol{
	// Greek letters.
	"alpha": symOrd("α"), "beta": symOrd("β"), "gamma": symOrd("γ"), "delta": symOrd("δ"), "epsilon": symOrd("ϵ"),
	"varepsilon": symOrd("ε"), "zeta": symOrd("ζ"), "eta": symOrd("η"), "theta": symOrd("θ"), "vartheta": symOrd("ϑ"),
	"iota": symOrd("ι"), "kappa": symOrd("κ"), "varkappa": symOrd("ϰ"), "lambda": symOrd("λ"), "mu": symOrd("μ"),
	"nu": symOrd("ν"), "xi": symOrd("ξ"), "omicron": symOrd("ο"), "pi": symOrd("π"), "varpi": symOrd("ϖ"), "rho": symOrd("ρ"),
	"varrho": symOrd("ϱ"), "sigma": symOrd("σ"), "varsigma": symOrd("ς"), "tau": symOrd("τ"), "upsilon": symOrd("υ"),
	"phi": symOrd("ϕ"), "varphi": symOrd("φ"), "chi": symOrd("χ"), "psi": symOrd("ψ"), "omega": symOrd("ω"),
	"Gamma": symOrd("Γ"), "Delta": symOrd("Δ"), "Theta": symOrd("Θ"), "Lambda": symOrd("Λ"), "Xi": symOrd("Ξ"),
	"Pi": symOrd("Π"), "Sigma": symOrd("Σ"), "Upsilon": symOrd("Υ"), "Phi": symOrd("Φ"), "Psi": symOrd("Ψ"),
	"Omega": symOrd("Ω"), "digamma": symOrd("ϝ"),
	// Letter-like symbols.
	"infty": symOrd("∞"), "partial": symOrd("∂"), "nabla": symOrd("∇"), "hbar": symOrd("ℏ"), "hslash": symOrd("ℏ"),
	"ell": symOrd("ℓ"), "Re": symOrd("ℜ"), "Im": symOrd("ℑ"), "aleph": symOrd("ℵ"), "beth": symOrd("ℶ"), "wp": symOrd("℘"),
	"emptyset": symOrd("∅"), "varnothing": symOrd("∅"), "forall": symOrd("∀"), "exists": symOrd("∃"),
	"nexists": symOrd("∄"), "neg": symOrd("¬"), "lnot": symOrd("¬"), "top": symOrd("⊤"), "bot": symOrd("⊥"),
	"angle": symOrd("∠"), "measuredangle": symOrd("∡"), "triangle": symOrd("△"), "square": symOrd("□"),
	"Box": symOrd("□"), "blacksquare": symOrd("■"), "Diamond": symOrd("◇"), "diamond": symOrd("⋄"),
	"prime": symOrd("′"), "backprime": symOrd("‵"), "degree": symOrd("°"), "dagger": symOrd("†"),
	"ddagger": symOrd("‡"), "checkmark": symOrd("✓"), "S": symOrd("§"), "P": symOrd("¶"), "copyright": symOrd("©"),
	"pounds": symOrd("£"), "euro": symOrd("€"), "imath": symOrd("ı"), "jmath": symOrd("ȷ"), "complement": symOrd("∁"),
	"clubsuit": symOrd("♣"), "diamondsuit": symOrd("♢"), "heartsuit": symOrd("♡"), "spadesuit": symOrd("♠"),
	"flat": symOrd("♭"), "natural": symOrd("♮"), "sharp": symOrd("♯"), "mho": symOrd("℧"), "eth": symOrd("ð"),
	"ldots": symOrd("…"), "dots": symOrd("…"), "dotsc": symOrd("…"), "dotsb": symOrd("⋯"), "dotsm": symOrd("⋯"),
	"dotsi": symOrd("⋯"), "dotso": symOrd("…"), "cdots": symOrd("⋯"), "vdots": symOrd("⋮"), "ddots": symOrd("⋱"),
	"iddots": symOrd("⋰"), "therefore": symRel("∴"), "because": symRel("∵"),
	"|": symOrd("‖"), "#": symOrd("#"), "$": symOrd("$"), "%": symOrd("%"), "&": symOrd("&"), "_": symOrd("_"),
	"vert": symOrd("|"), "Vert": symOrd("‖"), "lvert": {"|", mathOpen, false}, "rvert": {"|", mathClose, false},
	"lVert": {"‖", mathOpen, false}, "rVert": {"‖", mathClose, false},
	"{": {"{", mathOpen, false}, "}": {"}", mathClose, false}, "lbrace": {"{", mathOpen, false},
	"rbrace": {"}", mathClose, false}, "langle": {"⟨", mathOpen, false}, "rangle": {"⟩", mathClose, false},
	"lfloor": {"⌊", mathOpen, false}, "rfloor": {"⌋", mathClose, false}, "lceil": {"⌈", mathOpen, false},
	"rceil": {"⌉", mathClose, false}, "lbrack": {"[", mathOpen, false}, "rbrack": {"]", mathClose, false},
	"backslash": symOrd("∖"), "slash": symOrd("/"),
	// Binary operators.
	"pm": symBin("±"), "mp": symBin("∓"), "times": symBin("×"), "div": symBin("÷"), "cdot": symBin("·"), "cdotp": symBin("·"),
	"ast": symBin("∗"), "star": symBin("⋆"), "circ": symBin("∘"), "bullet": symBin("•"), "oplus": symBin("⊕"),
	"ominus": symBin("⊖"), "otimes": symBin("⊗"), "oslash": symBin("⊘"), "odot": symBin("⊙"), "cup": symBin("∪"),
	"cap": symBin("∩"), "sqcup": symBin("⊔"), "sqcap": symBin("⊓"), "uplus": symBin("⊎"), "wedge": symBin("∧"),
	"land": symBin("∧"), "vee": symBin("∨"), "lor": symBin("∨"), "setminus": symBin("∖"), "smallsetminus": symBin("∖"),
	"wr": symBin("≀"), "amalg": symBin("⨿"), "bigtriangleup": symBin("△"), "bigtriangledown": symBin("▽"),
	"triangleleft": symBin("◁"), "triangleright": symBin("▷"), "bmod": symBin("mod"), "mod": symBin("mod"),
	"ltimes": symBin("⋉"), "rtimes": symBin("⋊"), "dotplus": symBin("∔"), "boxplus": symBin("⊞"),
	"boxtimes": symBin("⊠"), "divideontimes": symBin("⋇"), "intercal": symBin("⊺"),
	// Relations.
	"leq": symRel("≤"), "le": symRel("≤"), "geq": symRel("≥"), "ge": symRel("≥"), "neq": symRel("≠"), "ne": symRel("≠"),
	"leqslant": symRel("⩽"), "geqslant": symRel("⩾"), "ll": symRel("≪"), "gg": symRel("≫"), "lll": symRel("⋘"),
	"ggg": symRel("⋙"), "approx": symRel("≈"), "approxeq": symRel("≊"), "equiv": symRel("≡"), "sim": symRel("∼"),
	"simeq": symRel("≃"), "cong": symRel("≅"), "propto": symRel("∝"), "doteq": symRel("≐"), "triangleq": symRel("≜"),
	"coloneqq": symRel("≔"), "eqqcolon": symRel("≕"), "coloneq": symRel("≔"), "asymp": symRel("≍"),
	"prec": symRel("≺"), "succ": symRel("≻"), "preceq": symRel("⪯"), "succeq": symRel("⪰"), "in": symRel("∈"),
	"notin": symRel("∉"), "ni": symRel("∋"), "owns": symRel("∋"), "subset": symRel("⊂"), "supset": symRel("⊃"),
	"subseteq": symRel("⊆"), "supseteq": symRel("⊇"), "subsetneq": symRel("⊊"), "supsetneq": symRel("⊋"),
	"sqsubset": symRel("⊏"), "sqsupset": symRel("⊐"), "sqsubseteq": symRel("⊑"), "sqsupseteq": symRel("⊒"),
	"perp": symRel("⊥"), "parallel": symRel("∥"), "nparallel": symRel("∦"), "mid": symRel("∣"), "nmid": symRel("∤"),
	"vdash": symRel("⊢"), "dashv": symRel("⊣"), "models": symRel("⊨"), "vDash": symRel("⊨"), "Vdash": symRel("⊩"),
	"to": symRel("→"), "rightarrow": symRel("→"), "leftarrow": symRel("←"), "gets": symRel("←"),
	"leftrightarrow": symRel("↔"), "Rightarrow": symRel("⇒"), "Leftarrow": symRel("⇐"), "Leftrightarrow": symRel("⇔"),
	"iff": symRel("⟺"), "implies": symRel("⟹"), "impliedby": symRel("⟸"), "mapsto": symRel("↦"),
	"longmapsto": symRel("⟼"), "longrightarrow": symRel("⟶"), "longleftarrow": symRel("⟵"),
	"Longrightarrow": symRel("⟹"), "Longleftarrow": symRel("⟸"), "longleftrightarrow": symRel("⟷"),
	"Longleftrightarrow": symRel("⟺"), "uparrow": symRel("↑"), "downarrow": symRel("↓"), "updownarrow": symRel("↕"),
	"Uparrow": symRel("⇑"), "Downarrow": symRel("⇓"), "nearrow": symRel("↗"), "searrow": symRel("↘"),
	"swarrow": symRel("↙"), "nwarrow": symRel("↖"), "hookrightarrow": symRel("↪"), "hookleftarrow": symRel("↩"),
	"rightharpoonup": symRel("⇀"), "leftharpoonup": symRel("↼"), "rightleftharpoons": symRel("⇌"),
	"leadsto": symRel("⇝"), "rightsquigarrow": symRel("⇝"), "nrightarrow": symRel("↛"), "nleftarrow": symRel("↚"),
	"lt": symRel("<"), "gt": symRel(">"), "nless": symRel("≮"), "ngtr": symRel("≯"), "nleq": symRel("≰"),
	"ngeq": symRel("≱"), "lesssim": symRel("≲"), "gtrsim": symRel("≳"), "bowtie": symRel("⋈"), "smile": symRel("⌣"),
	"frown": symRel("⌢"), "colon": {":", mathPunct, false},
	// Big operators.
	"sum": symOp("∑"), "prod": symOp("∏"), "coprod": symOp("∐"), "int": {"∫", mathOp, false},
	"iint": {"∬", mathOp, false}, "iiint": {"∭", mathOp, false}, "oint": {"∮", mathOp, false},
	"oiint": {"∯", mathOp, false}, "bigcup": symOp("⋃"), "bigcap": symOp("⋂"), "bigsqcup": symOp("⨆"),
	"bigvee": symOp("⋁"), "bigwedge": symOp("⋀"), "bigoplus": symOp("⨁"), "bigotimes": symOp("⨂"),
	"bigodot": symOp("⨀"), "biguplus": symOp("⨄"),
}

// texFunctions are the function names that show as upright words. The
// value reports that their scripts are limits in display math.
var texFunctions = map[string]bool{
	"sin": false, "cos": false, "tan": false, "cot": false, "sec": false, "csc": false,
	"arcsin": false, "arccos": false, "arctan": false, "arccot": false, "sinh": false, "cosh": false,
	"tanh": false, "coth": false, "sech": false, "csch": false, "log": false, "ln": false, "lg": false,
	"exp": false, "arg": false, "deg": false, "dim": false, "hom": false, "ker": false, "sgn": false,
	"lim": true, "limsup": true, "liminf": true, "max": true, "min": true, "sup": true, "inf": true,
	"det": true, "gcd": true, "Pr": true, "argmax": true, "argmin": true, "injlim": true, "projlim": true,
	"tr": false, "Tr": false, "rank": false, "diag": false, "span": false, "erf": false,
}

// texSpaces are the spacing commands; "" shows nothing.
var texSpaces = map[string]string{
	",": " ", ":": " ", ";": " ", ">": " ", " ": " ", "thinspace": " ", "medspace": " ",
	"thickspace": " ", "enspace": " ", "quad": "  ", "qquad": "    ", "!": "", "negthinspace": "",
	"negmedspace": "", "negthickspace": "", "space": " ", "nobreakspace": " ",
}

// texIgnored are commands that change only the size or the style.
var texIgnored = map[string]bool{
	"displaystyle": true, "textstyle": true, "scriptstyle": true, "scriptscriptstyle": true,
	"big": true, "Big": true, "bigg": true, "Bigg": true, "bigl": true, "bigr": true, "Bigl": true,
	"Bigr": true, "biggl": true, "biggr": true, "Biggl": true, "Biggr": true, "bigm": true, "Bigm": true,
	"nonumber": true, "notag": true, "allowbreak": true, "strut": true, "hfill": true, "centering": true,
	"rm": true, "it": true, "bf": true, "sf": true, "tt": true, "cal": true, "normalsize": true,
	"small": true, "large": true, "Large": true, "tiny": true, "footnotesize": true, "huge": true,
	"relax": true, "displaylimits": true,
}

// texAccents are the accent commands and their combining marks.
var texAccents = map[string]string{
	"hat": "̂", "widehat": "̂", "check": "̌", "widecheck": "̌", "tilde": "̃",
	"widetilde": "̃", "acute": "́", "grave": "̀", "dot": "̇", "ddot": "̈",
	"dddot": "⃛", "breve": "̆", "bar": "̄", "vec": "⃗", "overrightarrow": "⃗",
	"overleftarrow": "⃖", "mathring": "̊", "overline": "̅", "underline": "̲",
}

// texDelimiters are the delimiter commands after \left and \right.
var texDelimiters = map[string]string{
	"{": "{", "}": "}", "lbrace": "{", "rbrace": "}", "langle": "⟨", "rangle": "⟩", "lfloor": "⌊",
	"rfloor": "⌋", "lceil": "⌈", "rceil": "⌉", "vert": "|", "Vert": "‖", "|": "‖", "lvert": "|",
	"rvert": "|", "lVert": "‖", "rVert": "‖", "lbrack": "[", "rbrack": "]", "backslash": "∖",
	"uparrow": "↑", "downarrow": "↓",
}

// texNegations are the negated forms of relations after \not.
var texNegations = map[string]string{
	"=": "≠", "<": "≮", ">": "≯", "≤": "≰", "≥": "≱", "∈": "∉", "∋": "∌", "⊂": "⊄", "⊃": "⊅",
	"⊆": "⊈", "⊇": "⊉", "≡": "≢", "∼": "≁", "≈": "≉", "≃": "≄", "≅": "≇", "∣": "∤", "∥": "∦",
	"∃": "∄", "⊢": "⊬", "⊨": "⊭", "≺": "⊀", "≻": "⊁",
}

// superscripts and subscripts map characters to their Unicode script forms.
var superscripts = map[rune]rune{
	'0': '⁰', '1': '¹', '2': '²', '3': '³', '4': '⁴', '5': '⁵', '6': '⁶', '7': '⁷', '8': '⁸', '9': '⁹',
	'+': '⁺', '−': '⁻', '-': '⁻', '=': '⁼', '(': '⁽', ')': '⁾',
	'a': 'ᵃ', 'b': 'ᵇ', 'c': 'ᶜ', 'd': 'ᵈ', 'e': 'ᵉ', 'f': 'ᶠ', 'g': 'ᵍ', 'h': 'ʰ', 'i': 'ⁱ', 'j': 'ʲ',
	'k': 'ᵏ', 'l': 'ˡ', 'm': 'ᵐ', 'n': 'ⁿ', 'o': 'ᵒ', 'p': 'ᵖ', 'r': 'ʳ', 's': 'ˢ', 't': 'ᵗ', 'u': 'ᵘ',
	'v': 'ᵛ', 'w': 'ʷ', 'x': 'ˣ', 'y': 'ʸ', 'z': 'ᶻ',
	'A': 'ᴬ', 'B': 'ᴮ', 'D': 'ᴰ', 'E': 'ᴱ', 'G': 'ᴳ', 'H': 'ᴴ', 'I': 'ᴵ', 'J': 'ᴶ', 'K': 'ᴷ', 'L': 'ᴸ',
	'M': 'ᴹ', 'N': 'ᴺ', 'O': 'ᴼ', 'P': 'ᴾ', 'R': 'ᴿ', 'T': 'ᵀ', 'U': 'ᵁ', 'V': 'ⱽ', 'W': 'ᵂ',
	'α': 'ᵅ', 'β': 'ᵝ', 'γ': 'ᵞ', 'δ': 'ᵟ', 'ε': 'ᵋ', 'ϵ': 'ᵋ', 'θ': 'ᶿ', 'ι': 'ᶥ', 'φ': 'ᵠ', 'ϕ': 'ᵠ',
	'χ': 'ᵡ', '′': '′', '∘': '°', '°': '°', '∗': '*',
}

var subscripts = map[rune]rune{
	'0': '₀', '1': '₁', '2': '₂', '3': '₃', '4': '₄', '5': '₅', '6': '₆', '7': '₇', '8': '₈', '9': '₉',
	'+': '₊', '−': '₋', '-': '₋', '=': '₌', '(': '₍', ')': '₎',
	'a': 'ₐ', 'e': 'ₑ', 'h': 'ₕ', 'i': 'ᵢ', 'j': 'ⱼ', 'k': 'ₖ', 'l': 'ₗ', 'm': 'ₘ', 'n': 'ₙ', 'o': 'ₒ',
	'p': 'ₚ', 'r': 'ᵣ', 's': 'ₛ', 't': 'ₜ', 'u': 'ᵤ', 'v': 'ᵥ', 'x': 'ₓ', 'ə': 'ₔ',
	'β': 'ᵦ', 'γ': 'ᵧ', 'ρ': 'ᵨ', 'φ': 'ᵩ', 'ϕ': 'ᵩ', 'χ': 'ᵪ',
}

// texFonts map the letters of a font command; nil keeps them.
var texFonts = map[string]func(rune) rune{
	"mathrm": nil, "mathit": nil, "mathbf": nil, "mathsf": nil, "mathtt": nil, "boldsymbol": nil,
	"bm": nil, "mathnormal": nil, "pmb": nil, "mathbfit": nil,
	"mathbb": doubleStruck, "mathcal": script, "mathscr": script, "mathfrak": fraktur,
}

// letterFont maps A-Z, a-z and 0-9 into a Unicode mathematical alphabet,
// with the letters that live in the Letterlike Symbols block.
func letterFont(upper, lower, digit rune, holes map[rune]rune) func(rune) rune {
	return func(r rune) rune {
		if h, ok := holes[r]; ok {
			return h
		}
		switch {
		case r >= 'A' && r <= 'Z' && upper != 0:
			return upper + r - 'A'
		case r >= 'a' && r <= 'z' && lower != 0:
			return lower + r - 'a'
		case r >= '0' && r <= '9' && digit != 0:
			return digit + r - '0'
		}
		return r
	}
}

var (
	doubleStruck = letterFont(0x1D538, 0x1D552, 0x1D7D8, map[rune]rune{
		'C': 'ℂ', 'H': 'ℍ', 'N': 'ℕ', 'P': 'ℙ', 'Q': 'ℚ', 'R': 'ℝ', 'Z': 'ℤ'})
	script = letterFont(0x1D49C, 0x1D4B6, 0, map[rune]rune{
		'B': 'ℬ', 'E': 'ℰ', 'F': 'ℱ', 'H': 'ℋ', 'I': 'ℐ', 'L': 'ℒ', 'M': 'ℳ', 'R': 'ℛ',
		'e': 'ℯ', 'g': 'ℊ', 'o': 'ℴ'})
	fraktur = letterFont(0x1D504, 0x1D51E, 0, map[rune]rune{
		'C': 'ℭ', 'H': 'ℌ', 'I': 'ℑ', 'R': 'ℜ', 'Z': 'ℨ'})
)
