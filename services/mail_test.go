/*
 * Copyright (c) 2026. Author: Ruslan Bikchentaev. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 * Перший приватний програміст.
 */

package services

import (
	"context"
	"reflect"
	"testing"
	"time"

	"gopkg.in/gomail.v2"

	"github.com/ruslanBik4/logs"
)

// ExampLeSendEmail  - пример отправки сообщения
func ExampLeSendEmail(from, to string) {

	mail := Mail{
		From:        from,
		To:          to,
		Body:        "you shall no pass!",
		Subject:     "massage subject text",
		ContentType: TYPE_PLAIN_TEXT, // TYPE_PLAIN_TEXT || TYPE_HTML
	}
	if err := Send(context.TODO(), "mail", mail); err != nil {
		logs.ErrorLog(err, mail)
	}
}

func TestExampLeSendEmail(t *testing.T) {
	// tests run from services/, so point to the config one level up
	ctx := context.WithValue(context.TODO(), "cfg_path", "../cfg/mail.yml")
	InitServices(ctx, "mail")
	out, _ := Connect("mail", nil)
	select {
	case <-out:
	case <-time.After(time.Second * 5):
		t.Fatal("timeout")
	}
	tests := []struct {
		name, from, to string
	}{
		// TODO: Add test cases.
		{
			"simple",
			"ruslan@gmail.com",
			"gomc.official@gmail.com",
		},
		{
			"simple",
			"ruslan@gmail.com",
			"vladi130330@ukr.net",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ExampLeSendEmail(tt.from, tt.to)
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
