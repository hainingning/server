package repository

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// PaymentReview is independent of the financial order status. Times are Unix seconds.
type PaymentReview struct {
	OrderID   int64 `gorm:"primaryKey;autoIncrement:false"`
	State     string
	Attempts  int
	RetryAt   int64
	UpdatedAt int64 `gorm:"autoUpdateTime:false"`
	Evidence  string
}

func (PaymentReview) TableName() string { return "payment_reconciliation" }

// LockReview must be called inside InTx after locking the order, always in that order.
func LockReview(ctx context.Context, tx Store, id int64) (*PaymentReview, error) {
	var review PaymentReview
	err := tx.DB().WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("order_id = ?", id).Take(&review).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &PaymentReview{OrderID: id}, nil
	}
	return &review, err
}
func (r *PaymentReview) Save(ctx context.Context, tx Store) error {
	r.UpdatedAt = time.Now().Unix()
	return tx.DB().WithContext(ctx).Clauses(clause.OnConflict{UpdateAll: true}).Create(r).Error
}

// ScheduleProbe bounds repeated gateway lookups. An unpaid result is not a failure.
func (r *PaymentReview) ScheduleProbe(now time.Time) bool {
	if now.Unix() < r.RetryAt {
		return false
	}
	delay := 5 * time.Minute << min(r.Attempts, 7)
	r.RetryAt = now.Add(min(delay, 6*time.Hour)).Unix()
	r.Attempts++
	return true
}
