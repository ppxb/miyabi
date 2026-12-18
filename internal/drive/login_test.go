package drive

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/ppxb/miyabi/internal/pan"
)

func TestLoginStoresAccountAndReturnsID(t *testing.T) {
	client := &stubClient{}
	d := newTestDrive(t, client)
	login, err := d.BeginLogin(t.Context(), Provider115)
	if err != nil {
		t.Fatal(err)
	}
	status, err := d.LoginStatus(t.Context(), Provider115, login.ID)
	if again, repeatErr := d.LoginStatus(t.Context(), Provider115, login.ID); repeatErr != nil || again != status {
		t.Fatal("repeated login status did not preserve the authorized account")
	}
	if err != nil || status.State != pan.LoginAuthorized || status.AccountID != testSource.AccountID {
		t.Fatalf("login status = %+v err=%v", status, err)
	}
	if got := testToken(t, d, testSource.AccountID).AccessToken; got != "login-access" {
		t.Fatalf("login token = %q", got)
	}
}

func TestLoginFinishesWithoutStoringEmptyAccountID(t *testing.T) {
	lookups := 0
	client := &stubClient{account: func(context.Context, string) (pan.Account, error) {
		lookups++
		return pan.Account{ID: "  "}, nil
	}}
	d := newTestDrive(t, client)
	login, err := d.BeginLogin(t.Context(), Provider115)
	if err != nil {
		t.Fatal(err)
	}
	status, err := d.LoginStatus(t.Context(), Provider115, login.ID)
	if err != nil || status.State != pan.LoginAuthorized || status.AccountID != "" {
		t.Fatalf("empty account status = %+v err=%v", status, err)
	}
	if count, err := d.database.PanAccount.Query().Count(t.Context()); err != nil || count != 0 {
		t.Fatalf("empty account id was stored: count=%d err=%v", count, err)
	}
	if again, err := d.LoginStatus(t.Context(), Provider115, login.ID); err != nil || again != status || lookups != 1 {
		t.Fatalf("empty account session was polled again: status=%+v err=%v lookups=%d", again, err, lookups)
	}
}

func TestLoginTrimsAccountID(t *testing.T) {
	client := &stubClient{account: func(context.Context, string) (pan.Account, error) {
		return pan.Account{ID: " 100 "}, nil
	}}
	d := newTestDrive(t, client)
	login, err := d.BeginLogin(t.Context(), Provider115)
	if err != nil {
		t.Fatal(err)
	}
	status, err := d.LoginStatus(t.Context(), Provider115, login.ID)
	if err != nil || status.State != pan.LoginAuthorized || status.AccountID != testSource.AccountID {
		t.Fatalf("trimmed login status = %+v err=%v", status, err)
	}
	records, err := d.database.PanAccount.Query().All(t.Context())
	if err != nil || len(records) != 1 || records[0].AccountID != testSource.AccountID {
		t.Fatalf("stored accounts = %+v err=%v", records, err)
	}
}

type observedLoginClient struct {
	*stubClient
	status    func() pan.LoginState
	exchanges int
	closes    int
}

func (client *observedLoginClient) LoginStatus(context.Context, *pan.Login) (pan.LoginState, error) {
	return client.status(), nil
}

func (client *observedLoginClient) ExchangeToken(ctx context.Context, login *pan.Login) (pan.Tokens, error) {
	client.exchanges++
	return client.stubClient.ExchangeToken(ctx, login)
}

func (client *observedLoginClient) Close() { client.closes++ }

func TestLoginRetriesAccountWithoutRepeatingExchange(t *testing.T) {
	lookups := 0
	client := &stubClient{account: func(context.Context, string) (pan.Account, error) {
		lookups++
		if lookups == 1 {
			return pan.Account{}, errors.New("temporary failure")
		}
		return pan.Account{ID: testSource.AccountID}, nil
	}}
	d := newTestDrive(t, client)
	observed := &observedLoginClient{stubClient: client, status: func() pan.LoginState { return pan.LoginAuthorized }}
	d.providers[Provider115] = newQRProvider(observed)
	login, err := d.BeginLogin(t.Context(), Provider115)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.LoginStatus(t.Context(), Provider115, login.ID); err == nil {
		t.Fatal("first lookup should fail")
	}
	status, err := d.LoginStatus(t.Context(), Provider115, login.ID)
	if err != nil || status.State != pan.LoginAuthorized || status.AccountID != testSource.AccountID {
		t.Fatal("account lookup did not recover")
	}
	if observed.exchanges != 1 || lookups != 2 {
		t.Fatalf("exchanges = %d, lookups = %d", observed.exchanges, lookups)
	}
}

func TestLoginPublishesOnlyLatestSuccessfulStart(t *testing.T) {
	provider := newQRProvider(&stubClient{})
	d := newDrive(nil, map[string]*storageProvider{Provider115: provider})
	defer d.Close()
	first, err := d.BeginLogin(t.Context(), Provider115)
	if err != nil {
		t.Fatal(err)
	}
	begin := provider.begin
	provider.begin = func(context.Context) (loginStart, error) { return loginStart{}, errors.New("start failed") }
	if _, err := d.BeginLogin(t.Context(), Provider115); err == nil || provider.session.id != first.ID {
		t.Fatal("failed start displaced an active session")
	}
	entered, release := make(chan struct{}), make(chan struct{})
	provider.begin = func(ctx context.Context) (loginStart, error) {
		close(entered)
		<-release
		return begin(ctx)
	}
	late := make(chan error, 1)
	go func() { _, err := d.BeginLogin(t.Context(), Provider115); late <- err }()
	<-entered
	provider.begin = begin
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	generation := provider.generation
	if _, err := d.BeginLogin(canceled, Provider115); !errors.Is(err, context.Canceled) || generation != provider.generation {
		t.Error("canceled start superseded an in-flight login")
	}
	latest, err := d.BeginLogin(t.Context(), Provider115)
	close(release)
	if lateErr := <-late; lateErr == nil || err != nil || provider.session.id != latest.ID {
		t.Fatal("late start replaced a newer login")
	}
}

func TestLoginScannedStateAndProviderIsolation(t *testing.T) {
	state := pan.LoginScanned
	client := &observedLoginClient{stubClient: &stubClient{}, status: func() pan.LoginState { return state }}
	d := newDrive(nil, map[string]*storageProvider{
		Provider115:     newQRProvider(client),
		ProviderGuangya: newQRProvider(&stubClient{}),
	})
	defer d.Close()
	login, err := d.BeginLogin(t.Context(), Provider115)
	if err != nil {
		t.Fatal(err)
	}
	if status, err := d.LoginStatus(t.Context(), Provider115, login.ID); err != nil || status.State != pan.LoginScanned {
		t.Fatal("scan was not recorded")
	}
	if _, err := d.BeginLogin(t.Context(), ProviderGuangya); err != nil {
		t.Fatal(err)
	}
	state = pan.LoginWaiting
	if status, err := d.LoginStatus(t.Context(), Provider115, login.ID); err != nil || status.State != pan.LoginScanned {
		t.Fatal("a different provider or a waiting response reset the scanned session")
	}
}

func TestLoginReplacedDuringPollSkipsExchange(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	client := &observedLoginClient{stubClient: &stubClient{}, status: func() pan.LoginState {
		close(entered)
		<-release
		return pan.LoginAuthorized
	}}
	d := newDrive(nil, map[string]*storageProvider{Provider115: newQRProvider(client)})
	defer d.Close()
	first, err := d.BeginLogin(t.Context(), Provider115)
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan LoginStatus, 1)
	go func() { status, _ := d.LoginStatus(t.Context(), Provider115, first.ID); result <- status }()
	<-entered
	_, err = d.BeginLogin(t.Context(), Provider115)
	close(release)
	if status := <-result; err != nil || status.State != pan.LoginCanceled || client.exchanges != 0 {
		t.Fatal("replaced login proceeded to exchange")
	}
}

func TestLoginAccountLookupAllowsReplacement(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	client := &stubClient{account: func(context.Context, string) (pan.Account, error) {
		close(entered)
		<-release
		return pan.Account{ID: testSource.AccountID}, nil
	}}
	d := newTestDrive(t, client)
	first, err := d.BeginLogin(t.Context(), Provider115)
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan LoginStatus, 1)
	go func() { status, _ := d.LoginStatus(t.Context(), Provider115, first.ID); result <- status }()
	<-entered
	ctx, cancel := context.WithTimeout(t.Context(), loginPollWindow)
	defer cancel()
	_, err = d.BeginLogin(ctx, Provider115)
	close(release)
	if status := <-result; err != nil || status.State != pan.LoginCanceled {
		t.Fatal("account lookup blocked replacement or committed a stale login")
	}
	if accounts, err := d.Accounts(t.Context()); err != nil || len(accounts) != 0 {
		t.Fatal("stale login stored an account")
	}
}

func TestLoginSharedPollAndClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		polls := 0
		client := &observedLoginClient{stubClient: &stubClient{}, status: func() pan.LoginState {
			polls++
			<-release
			return pan.LoginWaiting
		}}
		other := &observedLoginClient{stubClient: &stubClient{}}
		d := newDrive(nil, map[string]*storageProvider{Provider115: newQRProvider(client), ProviderGuangya: {client: other}})
		login, err := d.BeginLogin(t.Context(), Provider115)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go d.LoginStatus(ctx, Provider115, login.ID)
		go d.LoginStatus(t.Context(), Provider115, login.ID)
		synctest.Wait()
		cancel()
		go d.Close()
		synctest.Wait()
		if polls != 1 || client.closes != 0 || other.closes != 0 {
			t.Error("poll was duplicated or clients closed before poll finished")
		}
		close(release)
		d.Close()
		if client.closes != 1 || other.closes != 1 {
			t.Fatal("expected each registered client to close exactly once")
		}
	})
}

func TestLoginRejectedDoesNotStoreAccount(t *testing.T) {
	client := &stubClient{
		account: func(_ context.Context, _ string) (pan.Account, error) {
			return pan.Account{}, errors.New("bad token")
		},
	}
	d := newTestDrive(t, client)
	login, err := d.BeginLogin(t.Context(), Provider115)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.LoginStatus(t.Context(), Provider115, login.ID); err == nil {
		t.Fatal("rejected login returned no error")
	}
	if accounts, err := d.Accounts(t.Context()); err != nil || len(accounts) != 0 {
		t.Fatalf("rejected login stored account: %+v err=%v", accounts, err)
	}
}
