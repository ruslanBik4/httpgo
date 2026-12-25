/*
 * Copyright (c) 2026. Author: Ruslan Bikchentaev. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 * Перший приватний програміст.
 */

package services

import (
	"context"
	"fmt"
	"net"
	"net/textproto"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gopkg.in/gomail.v2"
)

// ExampLeSendEmail  - пример отправки сообщения
func ExampLeSendEmail(from, to string) error {

	mail := Mail{
		From:        from,
		To:          to,
		Body:        "you shall no pass!",
		Subject:     "massage subject text",
		ContentType: TYPE_PLAIN_TEXT, // TYPE_PLAIN_TEXT || TYPE_HTML
	}

	return Send(context.TODO(), "mail", mail)
}

// smtpMessage is what the fake SMTP server received in one session
type smtpMessage struct {
	from, to, data string
}

// startFakeSMTP runs a minimal local SMTP server (no TLS, no AUTH) and returns its port and received messages
func startFakeSMTP(t *testing.T) (int, <-chan smtpMessage) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	received := make(chan smtpMessage, 10)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return // listener is closed
			}
			go serveFakeSMTP(conn, received)
		}
	}()

	return ln.Addr().(*net.TCPAddr).Port, received
}

func serveFakeSMTP(conn net.Conn, received chan<- smtpMessage) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	c := textproto.NewConn(conn)
	_ = c.PrintfLine("220 localhost fake SMTP")

	var msg smtpMessage
	for {
		line, err := c.ReadLine()
		if err != nil {
			return
		}

		switch cmd := strings.ToUpper(line); {
		case strings.HasPrefix(cmd, "MAIL FROM:"):
			msg.from = line[len("MAIL FROM:"):]
			_ = c.PrintfLine("250 OK")
		case strings.HasPrefix(cmd, "RCPT TO:"):
			msg.to = line[len("RCPT TO:"):]
			_ = c.PrintfLine("250 OK")
		case cmd == "DATA":
			_ = c.PrintfLine("354 go ahead")
			data, err := c.ReadDotBytes()
			if err != nil {
				return
			}
			msg.data = string(data)
			received <- msg
			_ = c.PrintfLine("250 OK")
		case cmd == "QUIT":
			_ = c.PrintfLine("221 bye")
			return
		default: // EHLO, HELO, RSET, NOOP
			_ = c.PrintfLine("250 OK")
		}
	}
}

// TestExampLeSendEmail needs neither cfg/mail.yml nor network: it writes a temporary config
// that points to a local fake SMTP server.
func TestExampLeSendEmail(t *testing.T) {
	port, received := startFakeSMTP(t)

	t.Setenv(MAIL_PASSWORD_ENV, "") // must not override the password from the config
	cfgPath := filepath.Join(t.TempDir(), "mail.yml")
	cfg := fmt.Sprintf("smtp-server: 127.0.0.1\nemail: test@example.com\npassword: test\nport: %d\n", port)
	require.NoError(t, os.WriteFile(cfgPath, []byte(cfg), 0o600))

	// fresh instance, so the test does not depend on the state of the global service
	AddService("mail", &mailService{name: "mail", out: make(chan any, 1)})
	t.Cleanup(func() { AddService("mail", mailServ) })

	InitServices(context.WithValue(context.TODO(), "cfg_path", cfgPath), "mail")
	out, err := Connect("mail", nil)
	require.NoError(t, err)
	select {
	case <-out:
	case <-time.After(time.Second * 5):
		t.Fatalf("timeout, service status: %s", Status("mail"))
	}

	tests := []struct {
		name, from, to, wantFrom string
	}{
		{"from message", "sender@example.com", "first@example.com", "sender@example.com"},
		{"default from config", "", "second@example.com", "test@example.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.NoError(t, ExampLeSendEmail(tt.from, tt.to))

			select {
			case msg := <-received:
				require.Contains(t, msg.from, "<"+tt.wantFrom+">")
				require.Contains(t, msg.to, "<"+tt.to+">")
				require.Contains(t, msg.data, "Subject: massage subject text")
				require.Contains(t, msg.data, "you shall no pass!")
			case <-time.After(time.Second * 5):
				t.Fatal("message was not delivered")
			}
		})
	}
}

func TestMail_validate(t *testing.T) {
	type fields struct {
		From        string
		To          string
		Subject     string
		ContentType string
		Body        string
		Attachments []string
	}
	tests := []struct {
		name    string
		fields  fields
		wantErr bool
	}{
		// TODO: Add test cases.
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mail := &Mail{
				From:        tt.fields.From,
				To:          tt.fields.To,
				Subject:     tt.fields.Subject,
				ContentType: tt.fields.ContentType,
				Body:        tt.fields.Body,
				Attachments: tt.fields.Attachments,
			}
			if err := mail.validate(); (err != nil) != tt.wantErr {
				t.Errorf("validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestVerifyMail(t *testing.T) {
	type args struct {
		email    string
		password string
	}
	tests := []struct {
		name string
		args args
	}{
		// TODO: Add test cases.
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			VerifyMail(tt.args.email, tt.args.password)
		})
	}
}

func Test_mailService_Close(t *testing.T) {
	type fields struct {
		name    string
		status  string
		mConfig struct {
			Server   string `yaml:"smtp-server"`
			Email    string `yaml:"email"`
			Password string `yaml:"password"`
			Port     int    `yaml:"port"`
		}
	}
	type args struct {
		out chan<- any
	}
	tests := []struct {
		name    string
		fields  fields
		args    args
		wantErr bool
	}{
		// TODO: Add test cases.
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mailServ := &mailService{
				name:    tt.fields.name,
				status:  tt.fields.status,
				mConfig: tt.fields.mConfig,
			}
			if err := mailServ.Close(tt.args.out); (err != nil) != tt.wantErr {
				t.Errorf("Close() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func Test_mailService_Connect(t *testing.T) {
	type fields struct {
		name    string
		status  string
		mConfig struct {
			Server   string `yaml:"smtp-server"`
			Email    string `yaml:"email"`
			Password string `yaml:"password"`
			Port     int    `yaml:"port"`
		}
	}
	type args struct {
		in <-chan any
	}
	tests := []struct {
		name    string
		fields  fields
		args    args
		wantOut chan any
		wantErr bool
	}{
		// TODO: Add test cases.
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mailServ := &mailService{
				name:    tt.fields.name,
				status:  tt.fields.status,
				mConfig: tt.fields.mConfig,
			}
			gotOut, err := mailServ.Connect(tt.args.in)
			if (err != nil) != tt.wantErr {
				t.Errorf("Connect() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !reflect.DeepEqual(gotOut, tt.wantOut) {
				t.Errorf("Connect() gotOut = %v, want %v", gotOut, tt.wantOut)
			}
		})
	}
}

func Test_mailService_Get(t *testing.T) {
	type fields struct {
		name    string
		status  string
		mConfig struct {
			Server   string `yaml:"smtp-server"`
			Email    string `yaml:"email"`
			Password string `yaml:"password"`
			Port     int    `yaml:"port"`
		}
	}
	type args struct {
		ctx      context.Context
		messages []any
	}
	tests := []struct {
		name         string
		fields       fields
		args         args
		wantResponse any
		wantErr      bool
	}{
		// TODO: Add test cases.
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mailServ := &mailService{
				name:    tt.fields.name,
				status:  tt.fields.status,
				mConfig: tt.fields.mConfig,
			}
			gotResponse, err := mailServ.Get(tt.args.ctx, tt.args.messages...)
			if (err != nil) != tt.wantErr {
				t.Errorf("Get() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !reflect.DeepEqual(gotResponse, tt.wantResponse) {
				t.Errorf("Get() gotResponse = %v, want %v", gotResponse, tt.wantResponse)
			}
		})
	}
}

func Test_mailService_Init(t *testing.T) {
	type fields struct {
		name    string
		status  string
		mConfig struct {
			Server   string `yaml:"smtp-server"`
			Email    string `yaml:"email"`
			Password string `yaml:"password"`
			Port     int    `yaml:"port"`
		}
	}
	type args struct {
		ctx context.Context
	}
	tests := []struct {
		name    string
		fields  fields
		args    args
		wantErr bool
	}{
		// TODO: Add test cases.
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mailServ := &mailService{
				name:    tt.fields.name,
				status:  tt.fields.status,
				mConfig: tt.fields.mConfig,
			}
			if err := mailServ.Init(tt.args.ctx); (err != nil) != tt.wantErr {
				t.Errorf("Init() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func Test_mailService_Send(t *testing.T) {
	type fields struct {
		name    string
		status  string
		mConfig struct {
			Server   string `yaml:"smtp-server"`
			Email    string `yaml:"email"`
			Password string `yaml:"password"`
			Port     int    `yaml:"port"`
		}
	}
	type args struct {
		ctx      context.Context
		messages []any
	}
	tests := []struct {
		name    string
		fields  fields
		args    args
		wantErr bool
	}{
		// TODO: Add test cases.
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mailServ := &mailService{
				name:    tt.fields.name,
				status:  tt.fields.status,
				mConfig: tt.fields.mConfig,
			}
			if err := mailServ.Send(tt.args.ctx, tt.args.messages...); (err != nil) != tt.wantErr {
				t.Errorf("Send() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func Test_mailService_SendMail(t *testing.T) {
	type fields struct {
		name    string
		status  string
		mConfig struct {
			Server   string `yaml:"smtp-server"`
			Email    string `yaml:"email"`
			Password string `yaml:"password"`
			Port     int    `yaml:"port"`
		}
	}
	type args struct {
		ctx  context.Context
		mail *Mail
	}
	tests := []struct {
		name    string
		fields  fields
		args    args
		wantErr bool
	}{
		// TODO: Add test cases.
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mailServ := &mailService{
				name:    tt.fields.name,
				status:  tt.fields.status,
				mConfig: tt.fields.mConfig,
			}
			if err := mailServ.SendMail(tt.args.ctx, tt.args.mail); (err != nil) != tt.wantErr {
				t.Errorf("SendMail() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func Test_mailService_Status(t *testing.T) {
	type fields struct {
		name    string
		status  string
		mConfig struct {
			Server   string `yaml:"smtp-server"`
			Email    string `yaml:"email"`
			Password string `yaml:"password"`
			Port     int    `yaml:"port"`
		}
	}
	tests := []struct {
		name   string
		fields fields
		want   string
	}{
		// TODO: Add test cases.
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mailServ := &mailService{
				name:    tt.fields.name,
				status:  tt.fields.status,
				mConfig: tt.fields.mConfig,
			}
			if got := mailServ.Status(); got != tt.want {
				t.Errorf("Status() = %v, want %v", got, tt.want)
			}
		})
	}
}

func Test_mailService_getDialer(t *testing.T) {
	type fields struct {
		name    string
		status  string
		mConfig struct {
			Server   string `yaml:"smtp-server"`
			Email    string `yaml:"email"`
			Password string `yaml:"password"`
			Port     int    `yaml:"port"`
		}
	}
	tests := []struct {
		name   string
		fields fields
		want   *gomail.Dialer
	}{
		// TODO: Add test cases.
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mailServ := &mailService{
				name:    tt.fields.name,
				status:  tt.fields.status,
				mConfig: tt.fields.mConfig,
			}
			if got := mailServ.getDialer(); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("getDialer() = %v, want %v", got, tt.want)
			}
		})
	}
}

func Test_mailService_getMailStruct(t *testing.T) {
	type fields struct {
		name    string
		status  string
		mConfig struct {
			Server   string `yaml:"smtp-server"`
			Email    string `yaml:"email"`
			Password string `yaml:"password"`
			Port     int    `yaml:"port"`
		}
	}
	type args struct {
		messages []any
	}
	tests := []struct {
		name    string
		fields  fields
		args    args
		want    *Mail
		wantErr bool
	}{
		// TODO: Add test cases.
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mailServ := &mailService{
				name:    tt.fields.name,
				status:  tt.fields.status,
				mConfig: tt.fields.mConfig,
			}
			got, err := mailServ.getMailStruct(tt.args.messages...)
			if (err != nil) != tt.wantErr {
				t.Errorf("getMailStruct() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("getMailStruct() got = %v, want %v", got, tt.want)
			}
		})
	}
}

func Test_mailService_getStaticFilePath(t *testing.T) {
	type fields struct {
		name    string
		status  string
		mConfig struct {
			Server   string `yaml:"smtp-server"`
			Email    string `yaml:"email"`
			Password string `yaml:"password"`
			Port     int    `yaml:"port"`
		}
	}
	tests := []struct {
		name   string
		fields fields
		want   string
	}{
		// TODO: Add test cases.
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mailServ := &mailService{
				name:    tt.fields.name,
				status:  tt.fields.status,
				mConfig: tt.fields.mConfig,
			}
			if got := mailServ.getStaticFilePath(); got != tt.want {
				t.Errorf("getStaticFilePath() = %v, want %v", got, tt.want)
			}
		})
	}
}
