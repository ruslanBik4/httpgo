/*
 * Copyright (c) 2023-2026. Author: Ruslan Bikchentaev. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 * Перший приватний програміст.
 */

package services

import (
	"context"
	"fmt"
	netMail "net/mail"
	"os"
	"path/filepath"

	"github.com/pkg/errors"
	"gopkg.in/gomail.v2"
	"gopkg.in/yaml.v3"

	"github.com/ruslanBik4/logs"
)

type mailService struct {
	name    string
	status  string
	out     chan any
	mConfig mailConfig
}

// mailConfig - SMTP settings. Password may be omitted in the file and supplied via MAIL_PASSWORD.
type mailConfig struct {
	Server   string `yaml:"smtp-server"`
	Email    string `yaml:"email"`
	Password string `yaml:"password"`
	Port     int    `yaml:"port"`
}

// MAIL_PASSWORD_ENV - environment variable that overrides password from config file
const MAIL_PASSWORD_ENV = "MAIL_PASSWORD"

// load reads config from fileName; MAIL_PASSWORD env var takes precedence over the file.
func (c *mailConfig) load(fileName string) error {
	b, err := os.ReadFile(fileName)
	if err != nil {
		return errors.Wrap(err, "open file "+fileName)
	}

	if err := yaml.Unmarshal(b, c); err != nil {
		return errors.Wrap(err, "unmarshal "+fileName)
	}

	if pass, ok := os.LookupEnv(MAIL_PASSWORD_ENV); ok && pass != "" {
		c.Password = pass
	}
	if c.Password == "" {
		return errors.Errorf("mail password is empty: set %s or 'password' in %s", MAIL_PASSWORD_ENV, fileName)
	}

	return nil
}

// String masks password so the config is safe to print or log.
func (c mailConfig) String() string {
	return fmt.Sprintf("{Server:%s Email:%s Port:%d Password:***}", c.Server, c.Email, c.Port)
}

// Mail - тип данных для письма
type Mail struct {
	From        string
	To          string
	Subject     string
	ContentType string
	Body        string
	Attachments []string
}

var (
	mailServ *mailService = &mailService{name: "mail", out: make(chan any, 1)}
)

// PATH_FLAG - сиситемая константа - флаг пути к файлам конфигурации.
const PATH_FLAG = "-path"

// TYPE_PLAIN_TEXT - тип отправляемого сообщения - "Текст"
const TYPE_PLAIN_TEXT = "text/plain"

// TYPE_HTML - тип отправляемого сообщения - "HTML"
const TYPE_HTML = "text/html"

func (mailServ *mailService) Init(ctx context.Context) error {

	mailServ.status = STATUS_PREPARING
	cfg, ok := ctx.Value("cfg_path").(string)
	if !ok {
		cfg = "cfg/mail.yml" // relative to -path (project root)
	}

	fileName := filepath.Join(mailServ.getStaticFilePath(), cfg)
	if err := mailServ.mConfig.load(fileName); err != nil {
		mailServ.status = STATUS_ERROR
		return err
	}

	mailServ.status = STATUS_READY
	mailServ.out <- "ready"

	return nil
}

func (mailServ *mailService) Send(ctx context.Context, messages ...any) error {

	currentMail, err := mailServ.getMailStruct(messages...)
	if err != nil {
		return err
	}
	if err := mailServ.SendMail(ctx, currentMail); err != nil {
		return err
	}
	return nil
}

func (mailServ *mailService) SendMail(ctx context.Context, mail *Mail) error {

	m := gomail.NewMessage()
	from := mailServ.mConfig.Email
	if mail.From != "" {
		from = mail.From
	}
	m.SetHeader("From", from)
	m.SetHeader("To", mail.To)
	//m.SetAddressHeader("Cc", "dan@example.com", "Dan")
	m.SetHeader("Subject", mail.Subject)
	m.SetBody(mail.ContentType, mail.Body)
	for _, file := range mail.Attachments {
		m.Attach(file)
	}
	d := mailServ.getDialer()
	// Send the email to Bob, Cora and Dan.
	if err := d.DialAndSend(m); err != nil {
		logs.ErrorLog(err, mailServ.mConfig)
		return err
	}
	return nil
}

func (mailServ *mailService) Get(ctx context.Context, messages ...any) (response any, err error) {
	logs.DebugLog(messages)
	return nil, nil

}
func (mailServ *mailService) Connect(in <-chan any) (out chan any, err error) {

	return mailServ.out, nil
}
func (mailServ *mailService) Close(out chan<- any) error {

	close(out)

	return nil
}
func (mailServ *mailService) Status() string {

	return mailServ.status
}
func (mailServ *mailService) getStaticFilePath() string {

	for key, val := range os.Args {
		if val == PATH_FLAG && key+1 < len(os.Args) {
			return os.Args[key+1]
		}
	}
	return ""
}
func (mailServ *mailService) getDialer() *gomail.Dialer {
	return gomail.NewDialer(mailServ.mConfig.Server, mailServ.mConfig.Port, mailServ.mConfig.Email, mailServ.mConfig.Password)
}
func (mailServ *mailService) getMailStruct(messages ...any) (*Mail, error) {

	currentMail := new(Mail)
	for _, message := range messages {
		switch mess := message.(type) {
		case nil:
			return nil, &ErrServiceNotEnoughParameter{Name: "mail"}
		case Mail:
			currentMail = &mess
		case *Mail:
			if mess == nil {
				return nil, &ErrServiceNotEnoughParameter{Name: "mail"}
			}
			currentMail = mess
		default:
			return nil, &ErrServiceNotCorrectParamType{
				Name: mailServ.name,
			}

		}
	}
	if err := currentMail.validate(); err != nil {
		return nil, err
	}
	return currentMail, nil
}
func (mail *Mail) validate() error {

	if mail.To == "" {
		return &ErrServiceNotEnoughParameter{
			Name: "email To",
		}
	}
	if _, err := netMail.ParseAddress(mail.To); err != nil {
		return err
	}

	if mail.Subject == "" {
		return &ErrServiceNotEnoughParameter{
			Name: "mail Subject",
		}
	}
	if len(mail.Subject) > 255 {
		return errors.New("Massage Subject is too long")
	}
	if mail.ContentType != TYPE_HTML && mail.ContentType != TYPE_PLAIN_TEXT {
		return errors.New("Content type is illegal")
	}
	return nil
}

// VerifyMail - проверка на валидность email - адреса
func VerifyMail(email, password string) {

	if _, err := netMail.ParseAddress(email); err != nil {
		logs.ErrorLog(err, email)
		logs.DebugLog("Что-то неверное с вашей почтой, не смогу отослать письмо! %v", err)
		return
	}
}

func init() {
	AddService(mailServ.name, mailServ)
}
