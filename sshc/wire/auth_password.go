// auth_password.go holds passwordCallback.

package wire

import (
	"errors"
	"fmt"

	"golang.org/x/crypto/ssh"
)

// passwordCallback signs in with a password.
type passwordCallback func() (password string, err error)

// Password signs in with this password.
func Password(secret string) AuthMethod {
	return passwordCallback(func() (string, error) { return secret, nil })
}

// PasswordCallback signs in with the password that the function returns.
func PasswordCallback(prompt func() (secret string, err error)) AuthMethod {
	return passwordCallback(prompt)
}

func (cb passwordCallback) method() string { return "password" }

type passwordChangeMsg struct {
	Prompt   string `sshtype:"60"`
	Language string
}

func (cb passwordCallback) auth(x *authExchange) (authResult, []string, error) {
	pw, err := cb()
	if err != nil {
		return authFailure, nil, err
	}
	payload := ssh.Marshal(struct {
		Change   bool
		Password string
	}{false, pw})
	for {
		if err := x.request(cb.method(), payload); err != nil {
			return authFailure, nil, err
		}
		packet, err := x.readPacket()
		if err != nil {
			return authFailure, nil, err
		}
		if packet[0] != msgUserAuthPasswdReq {
			result, methods, ok, err := outcome(packet)
			if !ok {
				return authFailure, nil, unexpectedMessageError(msgUserAuthSuccess, packet[0])
			}
			return result, methods, err
		}
		var msg passwordChangeMsg
		if err := ssh.Unmarshal(packet, &msg); err != nil {
			return authFailure, nil, err
		}
		if x.config.PasswordChangeCallback == nil {
			return authFailure, nil, errors.New("ssh: the host wants a new password")
		}
		old, changed, err := x.config.PasswordChangeCallback(msg.Prompt, msg.Language)
		if err != nil {
			return authFailure, nil, err
		}
		payload = ssh.Marshal(struct {
			Change   bool
			Old, New string
		}{true, old, changed})
	}
}

// KeyboardInteractiveChallenge asks the questions of the host and returns the answers. The host can call it many times.
type KeyboardInteractiveChallenge func(name, instruction string, questions []string, echos []bool) (answers []string, err error)

type keyboardInteractive struct {
	challenge  KeyboardInteractiveChallenge
	submethods string
}

// KeyboardInteractive signs in with questions of the host.
func KeyboardInteractive(challenge KeyboardInteractiveChallenge) AuthMethod {
	return KeyboardInteractiveDevices(challenge, "")
}

// KeyboardInteractiveDevices is KeyboardInteractive that also names the devices the host is to ask with.
func KeyboardInteractiveDevices(challenge KeyboardInteractiveChallenge, submethods string) AuthMethod {
	return &keyboardInteractive{challenge, submethods}
}

func (k *keyboardInteractive) method() string { return "keyboard-interactive" }

type userAuthInfoRequestMsg struct {
	Name        string `sshtype:"60"`
	Instruction string
	Language    string
	NumPrompts  uint32
	Prompts     []byte `ssh:"rest"`
}

func (k *keyboardInteractive) auth(x *authExchange) (authResult, []string, error) {
	if err := x.request(k.method(), ssh.Marshal(struct{ Language, Submethods string }{"", k.submethods})); err != nil {
		return authFailure, nil, err
	}

	for asked := false; ; asked = true {
		packet, err := x.readPacket()
		if err != nil {
			return authFailure, nil, err
		}
		if packet[0] != msgUserAuthInfoRequest {
			result, methods, ok, err := outcome(packet)
			if !ok || err == nil && result == authFailure && !asked {
				err = unexpectedMessageError(msgUserAuthInfoRequest, packet[0])
			}
			return result, methods, err
		}

		questions, echos, msg, err := parsePrompts(packet)
		if err != nil {
			return authFailure, nil, err
		}
		answers, err := k.challenge(msg.Name, msg.Instruction, questions, echos)
		if err != nil {
			return authFailure, nil, err
		}
		if len(answers) != len(questions) {
			return authFailure, nil, fmt.Errorf("ssh: incorrect number of answers from keyboard-interactive callback %d (expected %d)", len(answers), len(questions))
		}
		response := ssh.Marshal(struct {
			Count uint32 `sshtype:"61"`
		}{uint32(len(answers))})
		for _, answer := range answers {
			response = append(response, wireString([]byte(answer))...)
		}
		if err := x.writePacket(response); err != nil {
			return authFailure, nil, err
		}
	}
}

// parsePrompts reads the questions of a message, and whether the answer to each can show.
func parsePrompts(packet []byte) (questions []string, echos []bool, msg userAuthInfoRequestMsg, err error) {
	if err := ssh.Unmarshal(packet, &msg); err != nil {
		return nil, nil, msg, err
	}
	rest := msg.Prompts
	for range msg.NumPrompts {
		question, r, ok := parseString(rest)
		if !ok || len(r) == 0 {
			return nil, nil, msg, errors.New("ssh: prompt format error")
		}
		questions = append(questions, string(question))
		echos = append(echos, r[0] != 0)
		rest = r[1:]
	}
	if len(rest) != 0 {
		return nil, nil, msg, errors.New("ssh: extra data following keyboard-interactive pairs")
	}
	return questions, echos, msg, nil
}
