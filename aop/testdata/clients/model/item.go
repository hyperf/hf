package model

type Item struct {
	ID   int64  `gorm:"primaryKey"`
	Name string `gorm:"size:64"`
}
