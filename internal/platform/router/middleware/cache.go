package middleware

import "github.com/gin-gonic/gin"

// NoStore запрещает клиентам и прокси сохранять ответы: в ответах API токены,
// переписка и ФИО, а URLCache на iOS пишет их на диск вместе с запросом.
func NoStore() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Next()
	}
}
