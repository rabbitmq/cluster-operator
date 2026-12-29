package resource

import (
	"errors"
	"fmt"
	"strings"

	rabbitmqv1beta1 "github.com/rabbitmq/cluster-operator/v2/api/v1beta1"
	"gopkg.in/ini.v1"
)

// ManagementPathPrefix returns the management plugin's HTTP path prefix with a leading slash and
// no trailing slash, or an empty string if no prefix is configured.
//
// The prefix can be set as management.path_prefix in additionalConfig, or as
// {rabbitmq_management, [{path_prefix, ...}]} in advancedConfig. As in RabbitMQ, advancedConfig
// takes precedence over additionalConfig.
func ManagementPathPrefix(config rabbitmqv1beta1.RabbitmqClusterConfigurationSpec) (string, error) {
	prefix, found, err := advancedConfigPathPrefix(config.AdvancedConfig)
	if err != nil {
		return "", err
	}
	if !found {
		prefix, err = additionalConfigPathPrefix(config.AdditionalConfig)
		if err != nil {
			return "", err
		}
	}

	prefix = strings.Trim(prefix, "/")
	if prefix == "" {
		return "", nil
	}
	return "/" + prefix, nil
}

func additionalConfigPathPrefix(additionalConfig string) (string, error) {
	iniFile, err := ini.Load([]byte(additionalConfig))
	if err != nil {
		return "", fmt.Errorf("failed to load spec.rabbitmq.additionalConfig: %w", err)
	}
	return iniFile.Section("").Key("management.path_prefix").String(), nil
}

// advancedConfigPathPrefix returns the path_prefix of the rabbitmq_management application in
// advancedConfig, and whether it is set. If the same key appears more than once, the last one wins.
//
// RabbitMQ evaluates advanced.config as an Erlang expression, so it may contain function calls and
// other syntax that this small parser does not support. If parsing fails, the error is returned
// only when the config mentions path_prefix, so that unrelated advanced configurations keep working
// as before.
func advancedConfigPathPrefix(advancedConfig string) (prefix string, found bool, err error) {
	if strings.TrimSpace(advancedConfig) == "" {
		return "", false, nil
	}

	term, err := parseErlangConfig(advancedConfig)
	if err != nil {
		if strings.Contains(advancedConfig, "path_prefix") {
			return "", false, fmt.Errorf("failed to parse spec.rabbitmq.advancedConfig to find the rabbitmq_management path_prefix: %w", err)
		}
		return "", false, nil
	}

	apps, ok := term.(erlList)
	if !ok {
		return "", false, nil
	}
	for _, app := range apps {
		appEnv, ok := keyValue(app, "rabbitmq_management")
		if !ok {
			continue
		}
		settings, ok := appEnv.(erlList)
		if !ok {
			continue
		}
		for _, setting := range settings {
			value, ok := keyValue(setting, "path_prefix")
			if !ok {
				continue
			}
			if s, ok := value.(erlString); ok {
				prefix, found = string(s), true
			}
		}
	}
	return prefix, found, nil
}

// keyValue returns V if term is the 2-tuple {key, V}.
func keyValue(term erlTerm, key string) (erlTerm, bool) {
	tuple, ok := term.(erlTuple)
	if !ok || len(tuple) != 2 {
		return nil, false
	}
	if atom, ok := tuple[0].(erlAtom); !ok || string(atom) != key {
		return nil, false
	}
	return tuple[1], true
}

// The types below represent the subset of Erlang terms needed to read advanced.config.
type (
	erlTerm   any
	erlAtom   string
	erlString string // a "string" literal or a binary such as <<"string">>
	erlList   []erlTerm
	erlTuple  []erlTerm
	erlOther  struct{} // a number, map or binary that is not a plain string
)

var errUnexpectedEOF = errors.New("unexpected end of input")

// parseErlangConfig parses a single Erlang term terminated by a full stop, as found in
// advanced.config. Comments start with % and run to the end of the line.
func parseErlangConfig(input string) (erlTerm, error) {
	p := &erlParser{input: input}
	term, err := p.term()
	if err != nil {
		return nil, err
	}
	p.skipSpace()
	if p.consume(".") {
		p.skipSpace()
	}
	if p.pos != len(p.input) {
		return nil, fmt.Errorf("unexpected %q at offset %d", p.input[p.pos], p.pos)
	}
	return term, nil
}

type erlParser struct {
	input string
	pos   int
}

func (p *erlParser) skipSpace() {
	for p.pos < len(p.input) {
		switch c := p.input[p.pos]; {
		case c == '%':
			for p.pos < len(p.input) && p.input[p.pos] != '\n' {
				p.pos++
			}
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			p.pos++
		default:
			return
		}
	}
}

func (p *erlParser) consume(s string) bool {
	if strings.HasPrefix(p.input[p.pos:], s) {
		p.pos += len(s)
		return true
	}
	return false
}

func (p *erlParser) expect(s string) error {
	p.skipSpace()
	if p.pos >= len(p.input) {
		return errUnexpectedEOF
	}
	if !p.consume(s) {
		return fmt.Errorf("expected %q at offset %d", s, p.pos)
	}
	return nil
}

func (p *erlParser) term() (erlTerm, error) {
	p.skipSpace()
	if p.pos >= len(p.input) {
		return nil, errUnexpectedEOF
	}
	switch c := p.input[p.pos]; {
	case c == '[':
		p.pos++
		elems, err := p.sequence("]")
		return erlList(elems), err
	case c == '{':
		p.pos++
		elems, err := p.sequence("}")
		return erlTuple(elems), err
	case strings.HasPrefix(p.input[p.pos:], "#{"):
		p.pos += 2
		return erlOther{}, p.mapEntries()
	case strings.HasPrefix(p.input[p.pos:], "<<"):
		p.pos += 2
		return p.binary()
	case c == '"':
		return p.strings()
	case c == '\'':
		s, err := p.quoted('\'')
		return erlAtom(s), err
	case c == '$':
		p.pos++
		p.consume(`\`) // escaped character literal such as $\n
		p.pos++
		if p.pos > len(p.input) {
			return nil, errUnexpectedEOF
		}
		return erlOther{}, nil
	case c == '-' || c == '+' || isDigit(c):
		return erlOther{}, p.number()
	case c >= 'a' && c <= 'z':
		atom := p.atom()
		if atom == "fun" {
			return p.funReference()
		}
		if p.remoteCall() {
			return erlOther{}, p.callArguments()
		}
		return erlAtom(atom), nil
	default:
		return nil, fmt.Errorf("unexpected %q at offset %d", c, p.pos)
	}
}

func (p *erlParser) atom() string {
	start := p.pos
	for p.pos < len(p.input) && isAtomChar(p.input[p.pos]) {
		p.pos++
	}
	return p.input[start:p.pos]
}

// remoteCall reports whether the atom just parsed is the module of a call such as
// public_key:pkix_verify_hostname_match_fun(https), which RabbitMQ documents for TLS settings in
// advanced.config. If it is, the module, colon and function name are consumed.
func (p *erlParser) remoteCall() bool {
	start := p.pos
	p.skipSpace()
	if p.consume(":") {
		p.skipSpace()
		if p.pos < len(p.input) && p.input[p.pos] >= 'a' && p.input[p.pos] <= 'z' {
			p.atom()
			p.skipSpace()
			if p.pos < len(p.input) && p.input[p.pos] == '(' {
				return true
			}
		}
	}
	p.pos = start
	return false
}

func (p *erlParser) callArguments() error {
	if err := p.expect("("); err != nil {
		return err
	}
	_, err := p.sequence(")")
	return err
}

// funReference parses a function reference such as fun module:function/1, after the fun keyword.
func (p *erlParser) funReference() (erlTerm, error) {
	p.skipSpace()
	if p.pos >= len(p.input) || p.input[p.pos] < 'a' || p.input[p.pos] > 'z' {
		return nil, fmt.Errorf("unsupported fun expression at offset %d", p.pos)
	}
	p.atom()
	p.skipSpace()
	if p.consume(":") {
		p.skipSpace()
		p.atom()
		p.skipSpace()
	}
	if err := p.expect("/"); err != nil {
		return nil, err
	}
	p.skipSpace()
	start := p.pos
	for p.pos < len(p.input) && isDigit(p.input[p.pos]) {
		p.pos++
	}
	if p.pos == start {
		return nil, fmt.Errorf("expected function arity at offset %d", p.pos)
	}
	return erlOther{}, nil
}

// sequence parses comma-separated terms up to and including the closing delimiter.
func (p *erlParser) sequence(closing string) ([]erlTerm, error) {
	var elems []erlTerm
	p.skipSpace()
	if p.consume(closing) {
		return elems, nil
	}
	for {
		elem, err := p.term()
		if err != nil {
			return nil, err
		}
		elems = append(elems, elem)
		p.skipSpace()
		if p.consume(",") {
			continue
		}
		return elems, p.expect(closing)
	}
}

func (p *erlParser) mapEntries() error {
	p.skipSpace()
	if p.consume("}") {
		return nil
	}
	for {
		if _, err := p.term(); err != nil {
			return err
		}
		if err := p.expect("=>"); err != nil {
			return err
		}
		if _, err := p.term(); err != nil {
			return err
		}
		p.skipSpace()
		if p.consume(",") {
			continue
		}
		return p.expect("}")
	}
}

// binary parses the segments of <<...>>. A binary made of a single string segment, such as
// <<"/prefix">> or <<"/prefix"/utf8>>, is returned as an erlString.
func (p *erlParser) binary() (erlTerm, error) {
	var segments []erlTerm
	p.skipSpace()
	if p.consume(">>") {
		return erlString(""), nil
	}
	for {
		segment, err := p.term()
		if err != nil {
			return nil, err
		}
		segments = append(segments, segment)
		p.skipSpace()
		if p.consume(":") { // size, e.g. <<1:8>>
			if _, err := p.term(); err != nil {
				return nil, err
			}
			p.skipSpace()
		}
		if p.consume("/") { // type specifiers, e.g. /utf8 or /big-unsigned-integer
			for p.pos < len(p.input) && (isAtomChar(p.input[p.pos]) || p.input[p.pos] == '-' || p.input[p.pos] == ':') {
				p.pos++
			}
			p.skipSpace()
		}
		if p.consume(",") {
			continue
		}
		if err := p.expect(">>"); err != nil {
			return nil, err
		}
		if len(segments) == 1 {
			if s, ok := segments[0].(erlString); ok {
				return s, nil
			}
		}
		return erlOther{}, nil
	}
}

// strings parses one or more adjacent string literals, which Erlang concatenates.
func (p *erlParser) strings() (erlTerm, error) {
	var sb strings.Builder
	for {
		s, err := p.quoted('"')
		if err != nil {
			return nil, err
		}
		sb.WriteString(s)
		p.skipSpace()
		if p.pos >= len(p.input) || p.input[p.pos] != '"' {
			return erlString(sb.String()), nil
		}
	}
}

// quoted parses a literal delimited by quote, starting at the opening quote.
func (p *erlParser) quoted(quote byte) (string, error) {
	p.pos++ // opening quote
	var sb strings.Builder
	for p.pos < len(p.input) {
		c := p.input[p.pos]
		p.pos++
		switch c {
		case quote:
			return sb.String(), nil
		case '\\':
			if p.pos >= len(p.input) {
				return "", errUnexpectedEOF
			}
			e := p.input[p.pos]
			p.pos++
			switch e {
			case 'n':
				sb.WriteByte('\n')
			case 't':
				sb.WriteByte('\t')
			case 'r':
				sb.WriteByte('\r')
			case 's':
				sb.WriteByte(' ')
			default:
				sb.WriteByte(e)
			}
		default:
			sb.WriteByte(c)
		}
	}
	return "", errUnexpectedEOF
}

// number skips an integer or float, including forms such as -1, 1.5e-3, 16#ff and 1_000.
func (p *erlParser) number() error {
	start := p.pos
	if p.input[p.pos] == '-' || p.input[p.pos] == '+' {
		p.pos++
	}
	for p.pos < len(p.input) {
		c := p.input[p.pos]
		switch {
		case isDigit(c) || c == '_' || c == '#' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z'):
			p.pos++
		case c == '.' && p.pos+1 < len(p.input) && isDigit(p.input[p.pos+1]):
			p.pos++
		case (c == '-' || c == '+') && (p.input[p.pos-1] == 'e' || p.input[p.pos-1] == 'E'):
			p.pos++
		default:
			if p.pos == start+1 && !isDigit(p.input[start]) {
				return fmt.Errorf("unexpected %q at offset %d", p.input[start], start)
			}
			return nil
		}
	}
	return nil
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func isAtomChar(c byte) bool {
	return c == '_' || c == '@' || isDigit(c) || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
