// API for ModMatchViewer :3
package modmatch

import (
	"crypto/subtle"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strconv"

	"github.com/PretendoNetwork/nex-go/v2"
	"github.com/PretendoNetwork/nex-go/v2/types"
	common_globals "github.com/PretendoNetwork/nex-protocols-common-go/v2/globals"
	"github.com/PretendoNetwork/nex-protocols-common-go/v2/match-making/database"
	notifications_types "github.com/PretendoNetwork/nex-protocols-go/v2/notifications/types"
	pqextended "github.com/PretendoNetwork/pq-extended"
	"github.com/SamtendoNetwork/mk7/modmatch"
)

type player struct {
	PID    uint64 `json:"pid"`
	Name   string `json:"name"`
	Online bool   `json:"online"`
}

type session struct {
	ID      uint32   `json:"id"`
	Owner   uint64   `json:"owner"`
	Max     int      `json:"max"`
	Info    string   `json:"info"`
	Players []player `json:"players"`
}

func Start(m *common_globals.MatchmakingManager, name func(uint64) string) {
	addr, token := os.Getenv("MODMATCH_HOST"), os.Getenv("MODMATCH_TOKEN")
	if addr == "" || len(token) < 24 {
		log.Println("modmatch: off")
		return
	}

	unregistered := func(id uint32, source uint64, targets []uint64) {
		e := notifications_types.NewNotificationEvent()
		e.PIDSource = types.NewPID(source)
		e.Type = 109000 // GatheringUnregistered
		e.Param1 = types.NewUInt32(id)
		common_globals.SendNotificationEvent(m.Endpoint, e, targets)
	}

	list := func(w http.ResponseWriter, r *http.Request) {
		m.Mutex.RLock()
		rows, err := m.Database.Query(`SELECT id, owner_pid, max_participants, COALESCE(description, ''), participants FROM matchmaking.gatherings WHERE registered=true AND cardinality(participants) > 0 ORDER BY id`)
		out := []session{}
		if err == nil {
			for rows.Next() {
				s := session{Players: []player{}}
				var pids []uint64
				if err = rows.Scan(&s.ID, &s.Owner, &s.Max, &s.Info, pqextended.Array(&pids)); err != nil {
					break
				}
				for _, pid := range pids {
					s.Players = append(s.Players, player{PID: pid, Online: m.Endpoint.FindConnectionByPID(pid) != nil})
				}
				out = append(out, s)
			}
			if err == nil {
				err = rows.Err()
			}
			rows.Close()
		}
		m.Mutex.RUnlock()
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		if name != nil {
			for _, s := range out {
				for i := range s.Players {
					s.Players[i].Name = name(s.Players[i].PID)
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(out)
	}

	act := func(w http.ResponseWriter, r *http.Request) {
		id64, err := strconv.ParseUint(r.URL.Query().Get("session"), 10, 32)
		if err != nil {
			http.Error(w, "bad session", 400)
			return
		}
		id := uint32(id64)

		m.Mutex.Lock()
		defer m.Mutex.Unlock()

		_, _, pids, _, nexErr := database.FindGatheringByID(m, id)
		if nexErr != nil {
			http.Error(w, "session not found", 404)
			return
		}

		if r.URL.Path == "/end" {
			if nexErr = database.UnregisterGathering(m, types.NewPID(2), id); nexErr == nil {
				unregistered(id, 2, pids)
			}
		} else {
			pid, err := strconv.ParseUint(r.URL.Query().Get("pid"), 10, 64)
			found := false
			for _, p := range pids {
				found = found || p == pid
			}
			if err != nil || !found {
				http.Error(w, "player not in session", 404)
				return
			}
			var c *nex.PRUDPConnection = m.Endpoint.FindConnectionByPID(pid)
			if c != nil {
				if nexErr = database.EndGatheringParticipation(m, id, c, ""); nexErr == nil {
					unregistered(id, pid, []uint64{pid})
				}
			} else {
				_, nexErr = database.RemoveParticipantFromGathering(m, id, pid)
			}
		}
		if nexErr != nil {
			http.Error(w, nexErr.Error(), 500)
			return
		}
		log.Printf("modmatch: %s %s from %s", r.URL.Path, r.URL.RawQuery, r.RemoteAddr)
		w.WriteHeader(204)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /sessions", list)
	mux.HandleFunc("POST /end", act)
	mux.HandleFunc("POST /kick", act)

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", os.Getenv("MODMATCH_ORIGIN"))
		w.Header().Set("Access-Control-Allow-Headers", "Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(204)
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "wrong password", 401)
			return
		}
		mux.ServeHTTP(w, r)
	})

	go func() { log.Println("modmatch:", http.ListenAndServe(addr, handler)) }()
}
