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
	for _, body := range []string{`{"code":1,"status":0,"pid":"test"}`, "invalid"} {
		gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.URL.Query().Get("act") != "order" {
				t.Errorf("unexpected request")
			}
			fmt.Fprint(w, body)
		}))
		defer gw.Close()
		repo := &closeOrderRepo{order: &orders.Order{Id: 1, UserId: 7, OrderNo: "example", Method: "EPay", Status: 1, PaymentCurrency: "CNY"}, transition: true}
		store := &reviewStore{closeOrderStore: &closeOrderStore{orders: repo}, payments: reviewPayment{endpoint: gw.URL}}
		l := NewCloseOrderLogic(orderOwner(7), &svc.ServiceContext{Store: store})
		for _, call := range []func(*dto.CloseOrderRequest) (*dto.OrderStatusResponse, error){l.CloseOrder, l.CloseOrder, l.CloseAsAdmin} {
			resp, err := call(&dto.CloseOrderRequest{OrderNo: "example"})
			if err != nil || !resp.CancelPending || repo.to != 0 || !repo.order.CancelRequested || repo.requests != 1 {
				t.Fatalf("wrong cancellation: %+v, %v", resp, err)
			}
		}
	}
}
func TestCancellationRequiresOwnerAndDurableIntent(t *testing.T) {
	repo := &closeOrderRepo{order: &orders.Order{Id: 1, UserId: 7, OrderNo: "example", Method: "EPayV2", Status: 1, Amount: 100, PaymentAmount: 100, PaymentCurrency: "CNY"}}
	s := &svc.ServiceContext{Store: &reviewStore{closeOrderStore: &closeOrderStore{orders: repo}}}
	req := &dto.CloseOrderRequest{OrderNo: "example"}
	for _, ctx := range []context.Context{context.Background(), orderOwner(8)} {
		if _, err := NewCloseOrderLogic(ctx, s).CloseOrder(req); err == nil || repo.requests != 0 {
			t.Fatal("accepted unauthorised cancellation")
		}
	}
	l := NewCloseOrderLogic(orderOwner(7), s)
	repo.requestErr = fmt.Errorf("database unavailable")
	if resp, err := l.CloseOrder(req); err == nil || resp != nil || repo.order.CancelRequested {
		t.Fatal("acknowledged uncommitted cancellation")
	}
	repo.requestErr = nil
	resp, err := l.CloseOrder(req)
	if err != nil || !resp.CancelPending || !repo.order.CancelRequested || repo.to != 0 {
		t.Fatal("unverifiable V2 order should stay reserved", err)
	}
	repo.order.Status = 2
	if _, err := l.CloseOrder(req); err != ErrPaymentReceived {
		t.Fatal("paid order shown as cancellation pending", err)
	}
}

func (r *closeOrderRepo) FindOneDetailsByOrderNo(ctx context.Context, no string) (*orders.Details, error) {
	o, err := r.FindOneByOrderNo(ctx, no)
	if err != nil {
		return nil, err
	}
	return &orders.Details{UserId: o.UserId, OrderNo: no, Status: o.Status, CancelRequested: o.CancelRequested}, nil
}

func (r *closeOrderRepo) QueryOrderListByPage(ctx context.Context, _, _ int, _ uint8, _, _ int64, _ string) (int64, []*orders.Details, error) {
	d, err := r.FindOneDetailsByOrderNo(ctx, r.order.OrderNo)
	return 1, []*orders.Details{d}, err
}

func TestCancelPendingOnlyShownWhileAwaitingPayment(t *testing.T) {
	o := &orders.Order{OrderNo: "example", UserId: 7, Method: "EPayV2", CancelRequested: true}
	s := &svc.ServiceContext{Store: &closeOrderStore{orders: &closeOrderRepo{order: o}}}
	ctx := orderOwner(7)
	for _, status := range []uint8{1, 2, 3, 4, 5} {
		o.Status = status
		detail, err := NewQueryOrderDetailLogic(ctx, s).QueryOrderDetail(&dto.QueryOrderDetailRequest{OrderNo: o.OrderNo})
		if err != nil || detail.Status != status || detail.CancelPending != (status == 1) {
			t.Fatalf("incorrect detail for status %d: %+v %v", status, detail, err)
		}
		list, err := NewQueryOrderListLogic(ctx, s).QueryOrderList(&dto.QueryOrderListRequest{})
		if err != nil || len(list.List) != 1 || list.List[0].CancelPending != detail.CancelPending {
			t.Fatalf("inconsistent list for status %d: %+v %v", status, list, err)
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
		if _, err := l.CloseAsAdmin(&dto.CloseOrderRequest{OrderNo: "example"}); err != nil || repo.to != 3 || repo.requests != 0 {
			t.Fatal(err)
		}
	}
}
