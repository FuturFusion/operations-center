package provisioning

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/FuturFusion/operations-center/shared/api"
)

// Placeholders of an anonymized BMC recording. Host names use the reserved
// ".example" domain. IP addresses use the documentation ranges, see
// bmcRecordingIPv4Placeholder and bmcRecordingIPv6Placeholder.
const (
	BMCRecordingServerPlaceholder           = "server01"
	BMCRecordingBMCHostPlaceholder          = "bmc.example"
	BMCRecordingServerHostPlaceholder       = "server.example"
	BMCRecordingOperationsCenterPlaceholder = "operations-center.example"
	BMCRecordingUsernamePlaceholder         = "bmc-user"
	BMCRecordingPasswordPlaceholder         = "<redacted>"
	BMCRecordingSerialNumberPlaceholder     = "SERIAL000001"
	BMCRecordingAssetTagPlaceholder         = "ASSET000001"
	BMCRecordingServiceTagPlaceholder       = "SERVICE000001"
	BMCRecordingSKUPlaceholder              = "SKU000001"
	BMCRecordingLicenseKeyPlaceholder       = "XXXXX-XXXXX-XXXXX-XXXXX-XXXXX"
	BMCRecordingTimeZonePlaceholder         = "Etc/UTC"
	BMCRecordingUTCOffsetPlaceholder        = "+00:00"
)

var (
	bmcRecordingMACPattern       = regexp.MustCompile(`^[0-9A-Fa-f]{2}([:-][0-9A-Fa-f]{2}){5}$`)
	bmcRecordingEUI64Pattern     = regexp.MustCompile(`^[0-9A-Fa-f]{2}([:-][0-9A-Fa-f]{2}){7}$`)
	bmcRecordingWWNPattern       = regexp.MustCompile(`^0x[0-9A-Fa-f]{16}$`)
	bmcRecordingUUIDPattern      = regexp.MustCompile(`^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$`)
	bmcRecordingIPv4Pattern      = regexp.MustCompile(`^(\d{1,3}\.){3}\d{1,3}$`)
	bmcRecordingTimestampPattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?[+-]\d{2}:\d{2}$`)
	bmcRecordingLicensePattern   = regexp.MustCompile(`^[0-9A-Z]{5}(-[0-9A-Z]{5}){4}$`)
	bmcRecordingLongHexPattern   = regexp.MustCompile(`^[0-9A-Fa-f]{2}([:-][0-9A-Fa-f]{2}){8,}$`)

	// bmcRecordingGenericPattern finds the values of the generic pass. At the
	// same position, the first alternative wins. So the longer hex sequences
	// come before the MAC address. The IPv6 alternative is loose. The
	// placeholder function checks the value.
	bmcRecordingGenericPattern = regexp.MustCompile(strings.Join([]string{
		// Timestamp with a time zone offset.
		`\b\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?[+-]\d{2}:\d{2}\b`,
		// License key, like the one of HPE iLO.
		`\b[0-9A-Z]{5}(?:-[0-9A-Z]{5}){4}\b`,
		// MAC address without separators in a UEFI device path.
		`\bMAC\([0-9A-Fa-f]{12}\b`,
		// World wide name in a UEFI device path.
		`\bFibre(?:Ex)?\(0x[0-9A-Fa-f]{16}\b`,
		// Hex sequence longer than an EUI-64, like a certificate fingerprint.
		`\b[0-9A-Fa-f]{2}(?:[:-][0-9A-Fa-f]{2}){8,}\b`,
		// EUI-64, like the one of an NVMe namespace.
		`\b[0-9A-Fa-f]{2}(?:[:-][0-9A-Fa-f]{2}){7}\b`,
		`\b[0-9A-Fa-f]{2}(?:[:-][0-9A-Fa-f]{2}){5}\b`,
		`\b[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}\b`,
		`\b(?:\d{1,3}\.){3}\d{1,3}\b`,
		`(?:[0-9A-Fa-f]{0,4}:){2,7}(?:(?:\d{1,3}\.){3}\d{1,3}|[0-9A-Fa-f]{0,4})`,
	}, "|"))

	// bmcRecordingVersionKeyPattern finds the key of a version before a value,
	// like FirmwareVersion or TpmFirmware. A version like 1.30.20.10 looks like
	// an IPv4 address.
	bmcRecordingVersionKeyPattern = regexp.MustCompile(`(?i)"([A-Za-z0-9_.@-]*(?:version|firmware|revision|microcode)[A-Za-z0-9_.@-]*)\\*"\s*:\s*\\*"$`)

	// bmcRecordingAddressKeyPattern finds a key that holds an address, like
	// FirmwareUpdateServerAddress. Its value is no version.
	bmcRecordingAddressKeyPattern = regexp.MustCompile(`(?i)address|host|server|gateway|dns|ntp|url|uri|ipv[46]|^ip|ip$`)

	// bmcRecordingFingerprintKeyPattern finds the key of a certificate
	// fingerprint or serial number before a value. Certificates stay as
	// recorded.
	bmcRecordingFingerprintKeyPattern = regexp.MustCompile(`(?i)"[A-Za-z0-9_.@-]*(?:fingerprint|thumbprint|serialnumber)\\*"\s*:\s*\\*"$`)

	// bmcRecordingLearnPattern finds the string values of keys that hold
	// identifying values, in JSON text.
	bmcRecordingLearnPattern = regexp.MustCompile(`(?i)"([A-Za-z0-9_.@:-]*(?:SerialNumber|ProtectedIdentificationNumber|ServiceTag|ServiceIdentification|AssetTag|SKU|HostName|FQDN|MACAddress|TimeZoneName|DateTimeLocalOffset|LicenseKey))"\s*:\s*"((?:[^"\\]|\\.)*)"`)

	// bmcRecordingURIHostPattern finds the host of a URI node in a UEFI device
	// path, like Uri(http://boot.example/boot.efi).
	bmcRecordingURIHostPattern = regexp.MustCompile(`\bUri\([A-Za-z][A-Za-z0-9+.-]*://([^/:\[\]\s"\\)]+)`)
)

// bmcRecordingMediaIDs find the IDs in the media URLs of Operations Center.
// The seed image ID derives from the seed configuration. The secure boot media
// ID derives from the enrolled certificates.
var bmcRecordingMediaIDs = []struct {
	pattern  *regexp.Regexp
	category bmcRecordingLearnCategory
}{
	{pattern: regexp.MustCompile(`/seeds/(?:[^/"\\\s]+/)*?deployment/([A-Za-z0-9_-]{4,})/`), category: bmcRecordingLearnCategory{format: "DEPLOYMENT%02d"}},
	{pattern: regexp.MustCompile(`/seeds/(?:[^/"\\\s]+/)+([A-Za-z0-9_-]{12})\.[A-Za-z0-9]+\b`), category: bmcRecordingLearnCategory{format: "SEEDIMAGE%03d"}},
	{pattern: regexp.MustCompile(`/secure-boot-media/([A-Za-z0-9_-]{12})\.[A-Za-z0-9]+\b`), category: bmcRecordingLearnCategory{format: "SBMEDIA%05d"}},
}

type bmcRecordingValueKind int

const (
	bmcRecordingValueMAC bmcRecordingValueKind = iota
	bmcRecordingValueEUI64
	bmcRecordingValueWWN
	bmcRecordingValueUUID
	bmcRecordingValueIPv4
	bmcRecordingValueIPv6
	bmcRecordingValueHex
)

// NewBMCRecordingRewrite collects the identifying values of a server, so an
// exported recording can be anonymized. The current address of Operations Center
// is passed in. It can differ from the address in the manifest. The manifest of
// an interrupted recording has no media URLs.
func NewBMCRecordingRewrite(server Server, manifest api.BMCRecordingManifest, operationsCenterAddress string) *BMCRecordingRewrite {
	replacements := []BMCRecordingReplacement{}
	seen := map[string]bool{}

	// The first replacement of a value wins.
	add := func(old string, replacement BMCRecordingReplacement) {
		if old == "" || seen[old] {
			return
		}

		seen[old] = true
		replacement.Old = old
		replacements = append(replacements, replacement)
	}

	addHost := func(rawURL string, placeholder string) {
		host := urlHostname(rawURL)

		// A URL holds an IPv6 address in brackets. Replacing the brackets too
		// keeps the URL valid.
		addr, err := netip.ParseAddr(host)
		if err == nil && addr.Is6() {
			add("["+host+"]", BMCRecordingReplacement{New: placeholder, CaseInsensitive: true})
		}

		add(host, BMCRecordingReplacement{New: placeholder, CaseInsensitive: true, WholeWord: true})
	}

	// The password comes first. So it is replaced everywhere, even if it equals
	// another value.
	add(server.BMCConfig.Password, BMCRecordingReplacement{New: BMCRecordingPasswordPlaceholder, WholeWord: true})
	// A user name like Administrator or root is also a common word.
	add(server.BMCConfig.Username, BMCRecordingReplacement{New: BMCRecordingUsernamePlaceholder, KeySuffix: "username"})
	addHost(server.BMCConfig.Endpoint, BMCRecordingBMCHostPlaceholder)
	addHost(manifest.BMCEndpoint, BMCRecordingBMCHostPlaceholder)
	addHost(server.ConnectionURL, BMCRecordingServerHostPlaceholder)
	add(server.Name, BMCRecordingReplacement{New: BMCRecordingServerPlaceholder, CaseInsensitive: true, WholeWord: true})
	add(manifest.Server, BMCRecordingReplacement{New: BMCRecordingServerPlaceholder, CaseInsensitive: true, WholeWord: true})
	addHost(operationsCenterAddress, BMCRecordingOperationsCenterPlaceholder)

	addHost(manifest.OperationsCenterAddress, BMCRecordingOperationsCenterPlaceholder)

	for _, mediaURL := range manifest.MediaURLs {
		addHost(mediaURL, BMCRecordingOperationsCenterPlaceholder)
	}

	// The token UUID is part of the media URL and grants access to the media.
	add(manifest.Request.TokenUUID, BMCRecordingReplacement{New: bmcRecordingUUIDPlaceholder(2), CaseInsensitive: true})

	macs := []string{}
	for _, data := range []api.BMCData{server.BMCData, manifest.BMCData} {
		add(data.ServerSerialNumber, BMCRecordingReplacement{New: BMCRecordingSerialNumberPlaceholder})
		add(data.ServerAssetTag, BMCRecordingReplacement{New: BMCRecordingAssetTagPlaceholder, WholeWord: true})
		add(data.BMCServiceIdentification, BMCRecordingReplacement{New: BMCRecordingServiceTagPlaceholder, WholeWord: true})
		add(data.ServerSKU, BMCRecordingReplacement{New: BMCRecordingSKUPlaceholder, WholeWord: true})
		add(data.ServerUUID, BMCRecordingReplacement{New: bmcRecordingUUIDPlaceholder(1), CaseInsensitive: true})
		add(data.ServerHostName, BMCRecordingReplacement{New: BMCRecordingServerHostPlaceholder, CaseInsensitive: true, WholeWord: true})

		for _, mac := range bmcDataMACAddresses(data) {
			key := normalizeMAC(mac)
			if !slices.Contains(macs, key) {
				macs = append(macs, key)
			}

			placeholder := bmcRecordingMACPlaceholder(slices.Index(macs, key) + 1)
			add(mac, BMCRecordingReplacement{New: placeholder, CaseInsensitive: true})

			// The generic pass misses a MAC address without separators.
			add(compactMAC(mac), BMCRecordingReplacement{New: compactMAC(placeholder), CaseInsensitive: true, WholeWord: true})
		}
	}

	return &BMCRecordingRewrite{
		Replacements:    replacements,
		GenericPatterns: true,
	}
}

func urlHostname(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}

	return u.Hostname()
}

// bmcDataMACAddresses returns every string of the BMC data that is a MAC
// address. The JSON walk finds them without a list of the fields.
func bmcDataMACAddresses(data api.BMCData) []string {
	raw, err := json.Marshal(data)
	if err != nil {
		return nil
	}

	var value any

	err = json.Unmarshal(raw, &value)
	if err != nil {
		return nil
	}

	var macs []string

	var walk func(value any)
	walk = func(value any) {
		switch value := value.(type) {
		case map[string]any:
			for _, key := range slices.Sorted(maps.Keys(value)) {
				walk(value[key])
			}

		case []any:
			for _, child := range value {
				walk(child)
			}

		case string:
			if bmcRecordingMACPattern.MatchString(value) && !slices.Contains(macs, value) {
				macs = append(macs, value)
			}
		}
	}

	walk(value)

	return macs
}

func normalizeMAC(mac string) string {
	return strings.ToLower(strings.ReplaceAll(mac, "-", ":"))
}

func compactMAC(mac string) string {
	return strings.NewReplacer(":", "", "-", "").Replace(mac)
}

func bmcRecordingMACPlaceholder(n int) string {
	return fmt.Sprintf("02:00:00:00:%02x:%02x", n>>8&0xff, n&0xff)
}

func bmcRecordingEUI64Placeholder(n int) string {
	return fmt.Sprintf("02:00:00:00:00:00:%02x:%02x", n>>8&0xff, n&0xff)
}

// bmcRecordingWWNPlaceholder uses the NAA 5 format with an empty company ID.
func bmcRecordingWWNPlaceholder(n int) string {
	return fmt.Sprintf("0x5000000000%06X", n&0xffffff)
}

func bmcRecordingUUIDPlaceholder(n int) string {
	return fmt.Sprintf("00000000-0000-4000-8000-%012x", n)
}

// bmcRecordingIPv4Placeholder uses the documentation range 203.0.113.0/24
// (RFC 5737). More addresses continue in 198.18.0.0/15 (RFC 2544), which is
// reserved for network tests. It holds 131072 addresses.
func bmcRecordingIPv4Placeholder(n int) string {
	if n < 255 {
		return fmt.Sprintf("203.0.113.%d", n)
	}

	n -= 254

	return fmt.Sprintf("198.%d.%d.%d", 18+(n>>16&0x1), n>>8&0xff, n&0xff)
}

// bmcRecordingIPv6Placeholder uses the documentation range 2001:db8::/32
// (RFC 3849).
func bmcRecordingIPv6Placeholder(n int) string {
	return fmt.Sprintf("2001:db8::%x", n)
}

// bmcRecordingGenericMap holds the placeholders of the generic pass. It lives
// on one rewrite, so the placeholders are stable within one archive only.
type bmcRecordingGenericMap struct {
	placeholders map[string]string
	used         map[string]bool
	next         map[bmcRecordingValueKind]int
}

func (m *bmcRecordingGenericMap) init() {
	if m.placeholders != nil {
		return
	}

	m.placeholders = map[string]string{}
	m.used = map[string]bool{}
	m.next = map[bmcRecordingValueKind]int{}
}

func bmcRecordingValueKey(value string) (string, bmcRecordingValueKind, bool) {
	switch {
	case bmcRecordingMACPattern.MatchString(value):
		return "mac:" + normalizeMAC(value), bmcRecordingValueMAC, true

	case bmcRecordingEUI64Pattern.MatchString(value):
		return "eui64:" + normalizeMAC(value), bmcRecordingValueEUI64, true

	case bmcRecordingWWNPattern.MatchString(value):
		return "wwn:" + strings.ToLower(value), bmcRecordingValueWWN, true

	case bmcRecordingUUIDPattern.MatchString(value):
		return "uuid:" + strings.ToLower(value), bmcRecordingValueUUID, true

	case bmcRecordingIPv4Pattern.MatchString(value):
		return "ipv4:" + value, bmcRecordingValueIPv4, true
	}

	addr, err := netip.ParseAddr(value)
	if err == nil && addr.Is6() {
		return "ipv6:" + addr.String(), bmcRecordingValueIPv6, true
	}

	return "", 0, false
}

// register maps an explicit value to its placeholder and keeps the
// placeholder itself from being replaced.
func (m *bmcRecordingGenericMap) register(old string, placeholder string) {
	m.init()

	m.used[placeholder] = true

	key, _, ok := bmcRecordingValueKey(old)
	if ok {
		m.placeholders[key] = placeholder
	}

	key, _, ok = bmcRecordingValueKey(placeholder)
	if ok {
		m.placeholders[key] = placeholder
	}
}

func (m *bmcRecordingGenericMap) placeholder(value string) string {
	m.init()

	key, kind, ok := bmcRecordingValueKey(value)
	if !ok {
		return value
	}

	if kind == bmcRecordingValueIPv4 && !isIdentifyingIPv4(value) {
		return value
	}

	if kind == bmcRecordingValueIPv6 && !isIdentifyingIPv6(value) {
		return value
	}

	placeholder, ok := m.placeholders[key]
	if ok {
		return spellLike(placeholder, value, kind)
	}

	// A value that already is a placeholder of the same kind stays.
	if m.used[value] {
		return value
	}

	for {
		m.next[kind]++
		n := m.next[kind]

		// The placeholders of a kind would repeat. Looking for a free one would
		// never end.
		if n > bmcRecordingPlaceholderCapacity[kind] {
			m.placeholders[key] = BMCRecordingPasswordPlaceholder

			return BMCRecordingPasswordPlaceholder
		}

		switch kind {
		case bmcRecordingValueMAC:
			placeholder = bmcRecordingMACPlaceholder(n)

		case bmcRecordingValueEUI64:
			placeholder = bmcRecordingEUI64Placeholder(n)

		case bmcRecordingValueWWN:
			placeholder = bmcRecordingWWNPlaceholder(n)

		case bmcRecordingValueUUID:
			placeholder = bmcRecordingUUIDPlaceholder(n)

		case bmcRecordingValueIPv4:
			placeholder = bmcRecordingIPv4Placeholder(n)

		case bmcRecordingValueIPv6:
			placeholder = bmcRecordingIPv6Placeholder(n)
		}

		if !m.used[placeholder] {
			break
		}
	}

	m.used[placeholder] = true
	m.placeholders[key] = placeholder

	// The placeholder in another spelling stays the same placeholder.
	placeholderKey, _, _ := bmcRecordingValueKey(placeholder)
	m.placeholders[placeholderKey] = placeholder

	return spellLike(placeholder, value, kind)
}

// longHexPlaceholder keeps the number of groups and the separator of a long
// hex sequence. The groups hold the number. A long hex sequence has at least
// nine groups, so the number never repeats.
func (m *bmcRecordingGenericMap) longHexPlaceholder(value string) string {
	m.init()

	key := "hex:" + normalizeMAC(value)

	placeholder, ok := m.placeholders[key]
	if ok {
		return placeholder
	}

	if m.used[value] {
		return value
	}

	separator := value[2:3]
	groups := make([]string, strings.Count(value, separator)+1)

	for placeholder == "" || m.used[placeholder] {
		m.next[bmcRecordingValueHex]++

		n := m.next[bmcRecordingValueHex]
		for i := len(groups) - 1; i >= 0; i-- {
			groups[i] = fmt.Sprintf("%02x", n&0xff)
			n >>= 8
		}

		placeholder = strings.Join(groups, separator)
	}

	m.used[placeholder] = true
	m.placeholders[key] = placeholder

	return placeholder
}

// bmcRecordingPlaceholderCapacity is the number of distinct placeholders of a
// kind.
var bmcRecordingPlaceholderCapacity = map[bmcRecordingValueKind]int{
	bmcRecordingValueMAC:   0xffff,
	bmcRecordingValueEUI64: 0xffff,
	bmcRecordingValueWWN:   0xffffff,
	bmcRecordingValueUUID:  1<<48 - 1,
	bmcRecordingValueIPv4:  254 + 0x1ffff,
	bmcRecordingValueIPv6:  math.MaxInt,
}

// spellLike writes an EUI-64 placeholder with the separator of the value. A
// UEFI device path uses dashes.
func spellLike(placeholder string, value string, kind bmcRecordingValueKind) string {
	if kind == bmcRecordingValueEUI64 && strings.Contains(value, "-") {
		return strings.ReplaceAll(placeholder, ":", "-")
	}

	return placeholder
}

// isIdentifyingIPv4 reports if the address can identify a system. Masks,
// the unspecified and the loopback address do not. Keeping them keeps the
// recording readable.
func isIdentifyingIPv4(value string) bool {
	ip := net.ParseIP(value).To4()
	if ip == nil {
		return false
	}

	return !ip.IsUnspecified() && !ip.IsLoopback() && ip[0] != 255
}

// isIdentifyingIPv6 reports if the address can identify a system. A link
// local address does, since it often holds the MAC address.
func isIdentifyingIPv6(value string) bool {
	addr, err := netip.ParseAddr(value)
	if err != nil {
		return false
	}

	return !addr.IsUnspecified() && !addr.IsLoopback() && !addr.IsMulticast()
}

func (r *BMCRecordingRewrite) applyGeneric(line string) string {
	matches := bmcRecordingGenericPattern.FindAllStringIndex(line, -1)
	if len(matches) == 0 {
		return line
	}

	var b strings.Builder
	last := 0
	for _, match := range matches {
		b.WriteString(line[last:match[0]])

		b.WriteString(r.genericReplacement(line, match[0], match[1]))
		last = match[1]
	}

	b.WriteString(line[last:])

	return b.String()
}

func (r *BMCRecordingRewrite) genericReplacement(line string, start int, end int) string {
	value := line[start:end]

	switch {
	case bmcRecordingTimestampPattern.MatchString(value):
		return utcTimestamp(value)

	case bmcRecordingLicensePattern.MatchString(value):
		return BMCRecordingLicenseKeyPlaceholder

	case strings.HasPrefix(value, "MAC("):
		compact := value[len("MAC("):]
		colon := compact[0:2] + ":" + compact[2:4] + ":" + compact[4:6] + ":" + compact[6:8] + ":" + compact[8:10] + ":" + compact[10:12]

		return "MAC(" + compactMAC(r.generic.placeholder(colon))

	case strings.HasPrefix(value, "Fibre"):
		node, wwn, _ := strings.Cut(value, "(")

		return node + "(" + r.generic.placeholder(wwn)

	case bmcRecordingLongHexPattern.MatchString(value):
		if bmcRecordingFingerprintKeyPattern.MatchString(line[max(0, start-128):start]) {
			return value
		}

		return r.generic.longHexPlaceholder(value)

	case keepGenericMatch(line, start, end):
		return value
	}

	return r.generic.placeholder(value)
}

// utcTimestamp converts an RFC 3339 timestamp to UTC. The offset reveals the
// time zone and with it the region of the server. The fraction of a second
// stays as is, so only the offset changes its length.
func utcTimestamp(value string) string {
	if strings.HasSuffix(value, BMCRecordingUTCOffsetPlaceholder) {
		return value
	}

	ts, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return value
	}

	fraction := bmcRecordingTimestampPattern.FindStringSubmatch(value)[1]

	return ts.UTC().Format("2006-01-02T15:04:05") + fraction + BMCRecordingUTCOffsetPlaceholder
}

// keepGenericMatch reports if a match of the generic pass is no identifying
// value. This is a version with four parts, or text like "Foo::Bar" that only
// looks like an IPv6 address.
func keepGenericMatch(line string, start int, end int) bool {
	value := line[start:end]

	if bmcRecordingIPv4Pattern.MatchString(value) {
		match := bmcRecordingVersionKeyPattern.FindStringSubmatch(line[max(0, start-128):start])

		return match != nil && !bmcRecordingAddressKeyPattern.MatchString(match[1])
	}

	if strings.Contains(value, ":") && !bmcRecordingMACPattern.MatchString(value) {
		return !isIPv6Boundary(line, start-1) || !isIPv6Boundary(line, end)
	}

	return false
}

func isIPv6Boundary(line string, i int) bool {
	if i < 0 || i >= len(line) {
		return true
	}

	return !isWordByte(line[i]) && line[i] != ':' && line[i] != '.'
}

// bmcRecordingLearnCategory maps the end of a key to the placeholder of its
// value.
type bmcRecordingLearnCategory struct {
	suffix          string
	format          string
	caseInsensitive bool
}

var bmcRecordingLearnCategories = []bmcRecordingLearnCategory{
	{suffix: "serialnumber", format: "SERIAL%06d"},
	{suffix: "protectedidentificationnumber", format: "SERIAL%06d"},
	{suffix: "servicetag", format: "SERVICE%06d"},
	{suffix: "serviceidentification", format: "SERVICE%06d"},
	{suffix: "assettag", format: "ASSET%06d"},
	{suffix: "sku", format: "SKU%06d"},
	{suffix: "hostname", format: "host%d.example", caseInsensitive: true},
	{suffix: "fqdn", format: "host%d.example", caseInsensitive: true},
}

// bmcRecordingLearnFixed maps the end of a key to a fixed placeholder of its
// value. The time zone reveals the region of the server.
var bmcRecordingLearnFixed = []struct {
	suffix      string
	placeholder func(value string) string
}{
	{suffix: "timezonename", placeholder: func(string) string { return BMCRecordingTimeZonePlaceholder }},
	{suffix: "datetimelocaloffset", placeholder: func(string) string { return BMCRecordingUTCOffsetPlaceholder }},
	{suffix: "licensekey", placeholder: maskLicenseKey},
}

// maskLicenseKey keeps the format of a license key. HPE iLO masks all but
// the last group itself.
func maskLicenseKey(value string) string {
	return strings.Map(func(c rune) rune {
		if c < unicode.MaxASCII && (unicode.IsLetter(c) || unicode.IsDigit(c)) {
			return 'X'
		}

		return c
	}, value)
}

// bmcRecordingFillerValues are values of identifying keys that identify
// nothing.
var bmcRecordingFillerValues = []string{"default", "localhost", "none", "null", "unknown", "unspecified"}

// bmcRecordingLearned holds the values that Learn has found.
type bmcRecordingLearned struct {
	replacements []BMCRecordingReplacement
	known        map[string]bool

	// certificateSerials holds the serial numbers of certificates. These are
	// part of the certificate itself, which stays as recorded.
	certificateSerials map[string]bool

	placeholders map[string]bool
	next         map[string]int
}

func (r *BMCRecordingRewrite) learn(line string) {
	r.learnText(line)

	var exchange api.BMCRecordingExchange

	err := json.Unmarshal([]byte(line), &exchange)
	if err != nil {
		return
	}

	r.learnBody(exchange.RequestBody, exchange.RequestBodyEncoding)
	r.learnBody(exchange.ResponseBody, exchange.ResponseBodyEncoding)
}

func (r *BMCRecordingRewrite) learnBody(body string, encoding string) {
	if encoding == api.BMCRecordingBodyEncodingBase64 {
		raw, err := base64.StdEncoding.DecodeString(body)
		if err != nil {
			return
		}

		body = string(raw)
	}

	r.learnText(body)
}

// learnText uses a regular expression and no JSON parser. So it also finds
// the values in a truncated body.
func (r *BMCRecordingRewrite) learnText(text string) {
	r.learnCertificateSerials(text)

	for _, match := range bmcRecordingLearnPattern.FindAllStringSubmatch(text, -1) {
		var value string

		err := json.Unmarshal([]byte(`"`+match[2]+`"`), &value)
		if err != nil {
			continue
		}

		r.learnValue(strings.ToLower(match[1]), value)
	}

	for _, mediaID := range bmcRecordingMediaIDs {
		for _, match := range mediaID.pattern.FindAllStringSubmatch(text, -1) {
			r.learnNumbered(match[1], mediaID.category)
		}
	}

	for _, match := range bmcRecordingURIHostPattern.FindAllStringSubmatch(text, -1) {
		_, err := netip.ParseAddr(match[1])
		if err != nil {
			r.learnValue("hostname", match[1])
		}
	}
}

func (r *BMCRecordingRewrite) initLearned() {
	l := &r.learned
	if l.known != nil {
		return
	}

	l.known = map[string]bool{}
	l.placeholders = map[string]bool{}
	l.next = map[string]int{}

	// A learned MAC address gets its placeholder from the generic pass, so
	// the explicit values have to be known there first.
	for _, replacement := range r.Replacements {
		l.known[replacement.Old] = true
		l.placeholders[replacement.New] = true
		r.generic.register(replacement.Old, replacement.New)
	}
}

func (r *BMCRecordingRewrite) learnValue(key string, value string) {
	r.initLearned()

	l := &r.learned
	if l.known[value] || l.placeholders[value] || l.certificateSerials[value] {
		return
	}

	if strings.HasSuffix(key, "macaddress") {
		r.learnMAC(value)
		return
	}

	for _, fixed := range bmcRecordingLearnFixed {
		if !strings.HasSuffix(key, fixed.suffix) {
			continue
		}

		placeholder := fixed.placeholder(value)
		if value == "" || placeholder == value {
			return
		}

		// The value is short or common, like an offset of "-06:00". So it is only
		// replaced as the value of its key.
		l.known[value] = true
		l.replacements = append(l.replacements, BMCRecordingReplacement{
			Old:       value,
			New:       placeholder,
			KeySuffix: fixed.suffix,
		})

		return
	}

	for _, category := range bmcRecordingLearnCategories {
		if !strings.HasSuffix(key, category.suffix) || !isLearnableValue(value) {
			continue
		}

		r.learnNumbered(value, category)

		return
	}
}

// learnNumbered replaces the value everywhere with the next free placeholder
// of the format.
func (r *BMCRecordingRewrite) learnNumbered(value string, category bmcRecordingLearnCategory) {
	r.initLearned()

	l := &r.learned
	if l.known[value] || l.placeholders[value] {
		return
	}

	placeholder := ""
	for placeholder == "" || l.placeholders[placeholder] {
		l.next[category.format]++
		placeholder = fmt.Sprintf(category.format, l.next[category.format])
	}

	l.known[value] = true
	l.placeholders[placeholder] = true
	l.replacements = append(l.replacements, BMCRecordingReplacement{
		Old:             value,
		New:             placeholder,
		CaseInsensitive: category.caseInsensitive,
		WholeWord:       true,
	})
}

// learnedReplacements skips the serial numbers of certificates. A serial
// number can be learned on a line before the line of its certificate.
func (r *BMCRecordingRewrite) learnedReplacements() []BMCRecordingReplacement {
	return slices.DeleteFunc(slices.Clone(r.learned.replacements), func(replacement BMCRecordingReplacement) bool {
		return r.learned.certificateSerials[replacement.Old]
	})
}

// learnCertificateSerials collects the serial numbers of the certificates in
// a JSON text. A certificate is an object with a CertificateString.
func (r *BMCRecordingRewrite) learnCertificateSerials(text string) {
	if !strings.Contains(text, "CertificateString") {
		return
	}

	var value any

	err := json.Unmarshal([]byte(text), &value)
	if err != nil {
		return
	}

	if r.learned.certificateSerials == nil {
		r.learned.certificateSerials = map[string]bool{}
	}

	var walk func(value any)
	walk = func(value any) {
		switch value := value.(type) {
		case map[string]any:
			serial, ok := value["SerialNumber"].(string)
			_, isCertificate := value["CertificateString"]
			if ok && isCertificate {
				r.learned.certificateSerials[serial] = true
			}

			for _, child := range value {
				walk(child)
			}

		case []any:
			for _, child := range value {
				walk(child)
			}
		}
	}

	walk(value)
}

// learnMAC adds a MAC address without separators. The generic pass handles
// the other spellings.
func (r *BMCRecordingRewrite) learnMAC(value string) {
	compact := strings.ToLower(compactMAC(value))
	if r.learned.known[compact] || len(compact) != 12 || strings.Trim(compact, "0") == "" || strings.Trim(compact, "f") == "" {
		return
	}

	colon := compact[0:2] + ":" + compact[2:4] + ":" + compact[4:6] + ":" + compact[6:8] + ":" + compact[8:10] + ":" + compact[10:12]
	if !bmcRecordingMACPattern.MatchString(colon) {
		return
	}

	r.learned.known[value] = true
	r.learned.known[compact] = true
	r.learned.replacements = append(r.learned.replacements, BMCRecordingReplacement{
		Old:             compact,
		New:             compactMAC(r.generic.placeholder(colon)),
		CaseInsensitive: true,
		WholeWord:       true,
	})
}

// isLearnableValue skips values that are too short or too common to be
// replaced everywhere in the recording. Such a value would change unrelated
// text.
func isLearnableValue(value string) bool {
	if len(value) < 4 || strings.ContainsFunc(value, unicode.IsSpace) {
		return false
	}

	if slices.Contains(bmcRecordingFillerValues, strings.ToLower(value)) {
		return false
	}

	// A short number like 1000 is also a speed or a size.
	if len(value) < 8 && strings.Trim(value, "0123456789") == "" {
		return false
	}

	// A value of one repeated character, like 0000000000 or "........".
	return strings.Trim(value, value[:1]) != ""
}
