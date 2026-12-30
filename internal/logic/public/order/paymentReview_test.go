package order

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/perfect-panel/server/internal/model/dto"
	orders "github.com/perfect-panel/server/internal/model/entity/order"
	"github.com/perfect-panel/server/internal/model/entity/payment"
	"github.com/perfect-panel/server/internal/repository"
	"github.com/perfect-panel/server/internal/svc"
	"github.com/perfect-panel/server/pkg/result"
)

type reviewStore struct {
	*closeOrderStore
	payments reviewPayment
}
type reviewPayment struct {
	repository.PaymentRepo
	endpoint string
}

func (s *reviewStore) Payment() repository.PaymentRepo { return s.payments }
func (p reviewPayment) FindOne(_ context.Context, id int64) (*payment.Payment, error) {
	return &payment.Payment{Id: id, Platform: "EPay", Config: fmt.Sprintf(`{"pid":"test","type":"alipay","url":%q,"key":"fake"}`, p.endpoint)}, nil
}
func TestIssuedV1CannotBeLocallyCancelled(t *testing.T) {
	for _, tc := range []struct {
		body string
		code uint32
	}{
		{`{"code":1,"status":0,"pid":"test"}`, 61006}, {"invalid", 61007},
	} {
		gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.URL.Query().Get("act") != "order" {
				t.Errorf("unexpected request")
			}
			fmt.Fprint(w, tc.body)
		}))
		defer gw.Close()
		repo := &closeOrderRepo{order: &orders.Order{Id: 1, OrderNo: "example", Method: "EPay", Status: 1, PaymentCurrency: "CNY"}, transition: true}
		store := &reviewStore{closeOrderStore: &closeOrderStore{orders: repo}, payments: reviewPayment{endpoint: gw.URL}}
		l := NewCloseOrderLogic(context.Background(), &svc.ServiceContext{Store: store})
		for _, call := range []func(*dto.CloseOrderRequest) error{l.CloseOrder, l.CloseAsAdmin} {
			err := call(&dto.CloseOrderRequest{OrderNo: "example"})
			body, ok := result.BuildHTTPResult(nil, err).Body.(*result.ResponseErrorBean)
			if !ok || body.Code != tc.code || repo.to != 0 {
				t.Fatalf("wrong cancellation: %v, %v", body, err)
			}
		}
	}
}
func TestPaymentProbeBackoff(t *testing.T) {
	r := &repository.PaymentReview{}
	now := time.Unix(12345, 0)
	for _, minutes := range []int{5, 10, 20, 40, 80, 160, 320, 360, 360} {
		if !r.ScheduleProbe(now) || r.ScheduleProbe(now) || r.RetryAt-now.Unix() != int64(minutes*60) {
			t.Fatal(r)
		}
		now = time.Unix(r.RetryAt, 0)
	}
}
func TestPaymentProbeLimitPreservesEvidence(t *testing.T) {
	r := &repository.PaymentReview{State: "confirmed", Evidence: "proof"}
	now := time.Unix(12345, 0)
	for i := 0; i < repository.MaxPaymentProbes; i++ {
		if !r.ScheduleProbe(now) || r.NeedsManualReview(now) {
			t.Fatal("stopped before grace period")
		}
		now = time.Unix(r.RetryAt, 0)
	}
	if r.ScheduleProbe(now) || !r.NeedsManualReview(now) {
		t.Fatal("unbounded payment probes")
	}
	r.RetryAt = -1
	if r.NeedsManualReview(now) || r.ScheduleProbe(now) || r.State != "confirmed" || r.Evidence != "proof" {
		t.Fatal("manual handoff repeated or lost evidence")
	}
}
func TestCloseRenewalDoesNotCreateInventory(t *testing.T) {
	for _, typ := range []uint8{2, 3} {
		repo := &closeOrderRepo{order: &orders.Order{OrderNo: "example", Type: typ, SubscribeId: 1, Status: 1}, transition: true}
		l := NewCloseOrderLogic(context.Background(), &svc.ServiceContext{Store: &closeOrderStore{orders: repo}})
		if err := l.CloseOrder(&dto.CloseOrderRequest{OrderNo: "example"}); err != nil || repo.to != 3 {
			t.Fatal(err)
		}
	}
}
