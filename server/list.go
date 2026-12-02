// list.go holds the session listing: the sessions of this server, and the sessions of the hosts that are up.

package server

import (
	"strings"

	"github.com/wow-look-at-my/go-containers/set"
)

// list describes each session. With all set it adds the sessions of every host that is up, but for those a mirror
// here shows. A host that fails to list them has a line in Output.
func (s *Server) list(all bool) Response {
	var resp Response
	shown := set.New[string]()
	for _, info := range s.mux.List() {
		resp.Sessions = append(resp.Sessions, SessionLine{
			Name: info.Name, Windows: len(info.Windows), Attached: info.Attached,
			Created: info.Created.Unix(), Cols: info.Cols, Rows: info.Rows, Host: info.Host,
		})
		if info.Host != "" {
			shown.Add(info.Host + "\t" + info.Target)
		}
	}
	if !all {
		return resp
	}
	var failed []string
	for _, host := range s.hosts.Up() {
		names, err := s.hosts.Sessions(host)
		if err != nil {
			failed = append(failed, err.Error())
			continue
		}
		for _, name := range names {
			if !shown.Contains(host + "\t" + name) {
				resp.Sessions = append(resp.Sessions, SessionLine{Name: name, Host: host, Remote: true})
			}
		}
	}
	resp.Output = strings.Join(failed, "\n")
	return resp
}
