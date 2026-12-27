// NSM masterlist: upstream (Cfx) server-list federation.
//
// NSM runs its own server list, but an NSM client must also be able to find
// and join *stock FiveM servers* - those are announced by Cfx's masterlist,
// not by ours. This file fetches Cfx's public server list, decodes the
// protobuf stream and merges the entries into the responses we serve, so the
// NSM server browser shows both networks at once.
//
// Design rules (mirrored by tools/masterlist/upstream_servers.py):
//
//   - Opt-in. The federation is off unless an upstream masterlist is
//     configured (-cfx-serverlist / NSM_CFX_SERVERLIST); by default the
//     list contains only NSM servers.
//   - Fail open. If Cfx is unreachable or answers with something we do not
//     understand we keep serving the NSM-only list.
//   - Never relay player identities. Cfx's stream carries per-player names
//     and identifiers; we decode the counters but drop the player list.
//   - Never relay secrets. Key-bearing server variables are stripped from
//     every upstream entry before it is served.
package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	// How long a fetched upstream list is reused before it is refreshed.
	upstreamListTTL = 60 * time.Second

	// Upper bound on a single upstream request.
	upstreamTimeout = 5 * time.Second

	// Upper bound on the upstream stream body we are willing to buffer.
	upstreamMaxBytes = 32 << 20
)

// upstreamServerListURL is the base URL of the upstream masterlist. Empty
// disables the federation entirely - it is opt-in, because the NSM server
// list is meant to list NSM servers and the federation is an extra.
var upstreamServerListURL = ""

// Server variables that are never republished by NSM.
var upstreamSensitiveVars = map[string]bool{
	"sv_licensekey":      true,
	"sv_licensekeytoken": true,
	"sv_nsmserverkey":    true,
	"sv_nucleustoken":    true,
	"sv_listingtoken":    true,
}

var (
	upstreamMu      sync.Mutex
	upstreamEntries = map[string]ServerData{}
	upstreamFetched time.Time
	upstreamLastErr string
)

// ---------------------------------------------------------------------------
// protobuf decoding
// ---------------------------------------------------------------------------
//
// master.Server { string EndPoint = 1; master.ServerData Data = 2; }
// master.ServerData {
//   int32 svMaxclients = 1; int32 clients = 2; int32 protocol = 3;
//   string hostname = 4; string gametype = 5; string mapname = 6;
//   repeated string resources = 8; string server = 9;
//   repeated master.Player players = 10; int32 iconVersion = 11;
//   map<string,string> vars = 12; bool enhancedHostSupport = 16;
//   int32 upvotePower = 17; repeated string connectEndPoints = 18;
//   int32 burstPower = 19; }

// pbEach walks a protobuf message and calls fn for every field.
func pbEach(data []byte, fn func(field, wire int, val uint64, raw []byte) error) error {
	i := 0
	for i < len(data) {
		key, n := binary.Uvarint(data[i:])
		if n <= 0 {
			return fmt.Errorf("malformed protobuf key")
		}
		i += n
		field := int(key >> 3)
		wire := int(key & 7)
		switch wire {
		case 0:
			v, n := binary.Uvarint(data[i:])
			if n <= 0 {
				return fmt.Errorf("malformed protobuf varint")
			}
			i += n
			if err := fn(field, wire, v, nil); err != nil {
				return err
			}
		case 1:
			if i+8 > len(data) {
				return fmt.Errorf("truncated protobuf 64-bit field")
			}
			if err := fn(field, wire, 0, data[i:i+8]); err != nil {
				return err
			}
			i += 8
		case 2:
			l, n := binary.Uvarint(data[i:])
			if n <= 0 {
				return fmt.Errorf("malformed protobuf length")
			}
			i += n
			if l > uint64(len(data)-i) {
				return fmt.Errorf("truncated protobuf field")
			}
			if err := fn(field, wire, 0, data[i:i+int(l)]); err != nil {
				return err
			}
			i += int(l)
		case 5:
			if i+4 > len(data) {
				return fmt.Errorf("truncated protobuf 32-bit field")
			}
			if err := fn(field, wire, 0, data[i:i+4]); err != nil {
				return err
			}
			i += 4
		default:
			return fmt.Errorf("unsupported protobuf wire type %d", wire)
		}
	}
	return nil
}

// decodeUpstreamMapEntry decodes one map<string,string> entry.
func decodeUpstreamMapEntry(raw []byte) (string, string) {
	key, value := "", ""
	_ = pbEach(raw, func(field, wire int, val uint64, b []byte) error {
		if wire != 2 {
			return nil
		}
		switch field {
		case 1:
			key = string(b)
		case 2:
			value = string(b)
		}
		return nil
	})
	return key, value
}

// decodeUpstreamServerData decodes one master.ServerData message.
func decodeUpstreamServerData(raw []byte) (ServerData, error) {
	var d ServerData
	resources := []string{}
	connectEndPoints := []string{}
	vars := map[string]string{}

	err := pbEach(raw, func(field, wire int, val uint64, b []byte) error {
		switch wire {
		case 0:
			switch field {
			case 1:
				d.SVMaxclients = int64(val)
			case 2:
				d.Clients = int64(val)
			case 3:
				d.Protocol = int64(val)
			case 11:
				d.IconVersion = int64(val)
			case 16:
				d.EnhancedHostSupport = val != 0
			case 17:
				d.UpvotePower = int64(val)
			case 19:
				d.BurstPower = int64(val)
			}
		case 2:
			switch field {
			case 4:
				d.Hostname = string(b)
			case 5:
				d.Gametype = string(b)
			case 6:
				d.Mapname = string(b)
			case 8:
				resources = append(resources, string(b))
			case 9:
				d.Server = string(b)
			case 12:
				key, value := decodeUpstreamMapEntry(b)
				if !upstreamSensitiveVars[strings.ToLower(key)] {
					vars[key] = value
				}
			case 18:
				connectEndPoints = append(connectEndPoints, string(b))
			}
			// field 10 (players) is intentionally ignored: NSM does not
			// republish another network's player list.
		}
		return nil
	})
	if err != nil {
		return d, err
	}
	if len(resources) > 0 {
		d.Resources = resources
	}
	if len(connectEndPoints) > 0 {
		d.ConnectEndPoints = connectEndPoints
	}
	d.Vars = vars
	return d, nil
}

// decodeUpstreamStream decodes a [4-byte LE length][protobuf master.Server]
// frame stream into a map of endpoint -> server data.
func decodeUpstreamStream(raw []byte) (map[string]ServerData, error) {
	out := map[string]ServerData{}
	for len(raw) > 0 {
		if len(raw) < 4 {
			return nil, fmt.Errorf("truncated frame header")
		}
		size := binary.LittleEndian.Uint32(raw[:4])
		raw = raw[4:]
		if uint64(size) > uint64(len(raw)) {
			return nil, fmt.Errorf("truncated frame payload")
		}
		payload := raw[:size]
		raw = raw[size:]

		endPoint := ""
		var data ServerData
		err := pbEach(payload, func(field, wire int, val uint64, b []byte) error {
			if wire != 2 {
				return nil
			}
			switch field {
			case 1:
				endPoint = string(b)
			case 2:
				d, err := decodeUpstreamServerData(b)
				if err != nil {
					return err
				}
				data = d
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if endPoint != "" {
			out[endPoint] = data
		}
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// fetching
// ---------------------------------------------------------------------------

func upstreamHTTPClient() *http.Client {
	return &http.Client{Timeout: upstreamTimeout}
}

// fetchUpstreamServers downloads and decodes the upstream server list.
func fetchUpstreamServers() (map[string]ServerData, error) {
	if upstreamServerListURL == "" {
		return map[string]ServerData{}, nil
	}

	req, err := http.NewRequest("GET", upstreamServerListURL+"/api/servers/streamRedir/", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "NSM-Masterlist/2")
	req.Header.Set("Accept", "application/octet-stream")

	resp, err := upstreamHTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("upstream masterlist answered %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, upstreamMaxBytes))
	if err != nil {
		return nil, err
	}

	return decodeUpstreamStream(body)
}

// upstreamServers returns the cached upstream list, refreshing it when it is
// stale. A failed refresh keeps the previous list, so a Cfx outage never
// empties the NSM browser.
func upstreamServers() map[string]ServerData {
	upstreamMu.Lock()
	defer upstreamMu.Unlock()

	if len(upstreamEntries) > 0 && time.Since(upstreamFetched) < upstreamListTTL {
		return upstreamEntries
	}

	fetched, err := fetchUpstreamServers()
	if err != nil {
		if upstreamLastErr != err.Error() {
			log.Printf("[upstream] fetch failed: %v", err)
			upstreamLastErr = err.Error()
		}
		return upstreamEntries
	}

	if upstreamLastErr != "" {
		log.Printf("[upstream] recovered")
		upstreamLastErr = ""
	}
	upstreamEntries = fetched
	upstreamFetched = time.Now()
	log.Printf("[upstream] %d upstream servers", len(fetched))
	return upstreamEntries
}

// upstreamSingle looks up one upstream server.
func upstreamSingle(endPoint string) (string, *ServerData) {
	if upstreamServerListURL == "" {
		return "", nil
	}

	req, err := http.NewRequest("GET", upstreamServerListURL+"/api/servers/single/"+endPoint, nil)
	if err != nil {
		return "", nil
	}
	req.Header.Set("User-Agent", "NSM-Masterlist/2")

	resp, err := upstreamHTTPClient().Do(req)
	if err != nil {
		return "", nil
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", nil
	}

	var payload struct {
		EndPoint string     `json:"EndPoint"`
		Data     ServerData `json:"Data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, upstreamMaxBytes)).Decode(&payload); err != nil {
		return "", nil
	}
	if payload.Data.Hostname == "" && payload.Data.Clients == 0 && payload.Data.Vars == nil {
		return "", nil
	}

	// Never republish another network's player list or key-bearing vars.
	payload.Data.Players = nil
	if payload.Data.Vars != nil {
		cleaned := map[string]string{}
		for k, v := range payload.Data.Vars {
			if !upstreamSensitiveVars[strings.ToLower(k)] {
				cleaned[k] = v
			}
		}
		payload.Data.Vars = cleaned
	}
	if payload.EndPoint == "" {
		payload.EndPoint = endPoint
	}
	return payload.EndPoint, &payload.Data
}

// upstreamIcon downloads one upstream server icon.
func upstreamIcon(endPoint, version string) ([]byte, bool) {
	if upstreamServerListURL == "" {
		return nil, false
	}

	url := upstreamServerListURL + "/api/servers/icon/" + endPoint + "/" + version + ".png"
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("User-Agent", "NSM-Masterlist/2")

	resp, err := upstreamHTTPClient().Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil || len(body) == 0 {
		return nil, false
	}
	return body, true
}

// upstreamServerListURLFromEnv resolves the configured upstream masterlist.
//
// The federation is opt-in: NSM_CFX_SERVERLIST must name an upstream
// masterlist (for example https://servers.fivem.net) for it to be used.
func upstreamServerListURLFromEnv() string {
	if v := strings.TrimSpace(os.Getenv("NSM_CFX_SERVERLIST")); v != "" {
		return strings.TrimRight(v, "/")
	}
	return ""
}
