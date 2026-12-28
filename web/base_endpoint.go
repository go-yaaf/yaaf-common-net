package web

import (
	"errors"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/go-yaaf/yaaf-common/entity"

	"github.com/go-yaaf/yaaf-common-net/model"
	"github.com/go-yaaf/yaaf-common-net/utils"
)

var errEnumNotFound = errors.New("not found")

const (
	UNKNOWN    int = 0 // Validate both API key and access token
	APIKEY     int = 1 // Skip API key validation
	SKIP_TOKEN int = 2 // Skip access token validation only (still validates API key)
	TOKEN      int = 3 // Skip both API key and access token validation (APIKEY | SKIP_TOKEN)

	tokenContextKey      = "__yaaf_token_data"
	tokenUtilsContextKey = "__yaaf_token_utils"
)

// BaseEndPoint is a base structure for all REST endpoints
type BaseEndPoint struct{}

// TokenFromRequest returns the access token from the X-ACCESS-TOKEN header,
// Authorization Bearer header (case-insensitive scheme), or token query parameter.
func TokenFromRequest(c *gin.Context) string {
	if token := c.GetHeader("X-ACCESS-TOKEN"); len(token) > 0 {
		return token
	}
	if auth := c.GetHeader("Authorization"); len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		if token := strings.TrimSpace(auth[7:]); len(token) > 0 {
			return token
		}
	}
	token, _ := c.GetQuery("token")
	return token
}

// GetTokenData extracts security token data from the request, reusing any token already parsed by middleware.
func (b *BaseEndPoint) GetTokenData(c *gin.Context) *model.TokenData {
	if val, exists := c.Get(tokenContextKey); exists {
		if td, ok := val.(*model.TokenData); ok {
			return td
		}
	}
	token := TokenFromRequest(c)
	if len(token) == 0 {
		return nil
	}
	tu := utils.TokenUtils()
	if val, exists := c.Get(tokenUtilsContextKey); exists {
		if serverTU, ok := val.(*utils.TokenUtilsStruct); ok && serverTU != nil {
			tu = serverTU
		}
	}
	td, err := tu.ParseToken(token)
	if err != nil {
		return nil
	}
	c.Set(tokenContextKey, td)
	return td
}

// GetTimezoneOffset returns the value of timezone offset header in minutes.
func (b *BaseEndPoint) GetTimezoneOffset(c *gin.Context) int {
	now := time.Now()
	_, offsetSeconds := now.Zone()
	localOffset := offsetSeconds / 60

	offset := c.GetHeader("X-TIMEZONE-OFFSET")
	clientOffset, err := strconv.Atoi(offset)
	if err != nil {
		return 0
	}
	return localOffset + clientOffset
}

// ResolveRemoteIp returns the client IP resolved via Gin's c.ClientIP(),
// which honors trusted proxies configured by Server.WithTrustedProxies and
// ignores spoofed X-Forwarded-For headers when no proxies are trusted.
func (b *BaseEndPoint) ResolveRemoteIp(c *gin.Context) string {
	return c.ClientIP()
}

// GetParamAsString extracts parameter value from query string or path as string.
func (b *BaseEndPoint) GetParamAsString(c *gin.Context, paramName string, defaultValue string) string {
	if str, ok := c.GetQuery(paramName); ok {
		return strings.Trim(str, " ")
	}
	if str, ok := c.Params.Get(paramName); ok {
		return strings.Trim(str, " ")
	}
	return defaultValue
}

// GetParamAsInt extracts parameter value from query string or path as int.
func (b *BaseEndPoint) GetParamAsInt(c *gin.Context, paramName string, defaultValue int) int {
	param, ok := c.GetQuery(paramName)
	if !ok {
		param, ok = c.Params.Get(paramName)
		if !ok {
			return defaultValue
		}
	}

	res, err := strconv.Atoi(param)
	if err != nil {
		return defaultValue
	}
	return res
}

// GetParamAsFloat extracts parameter value from query string or path as float64.
func (b *BaseEndPoint) GetParamAsFloat(c *gin.Context, paramName string, defaultValue float64) float64 {
	param, ok := c.GetQuery(paramName)
	if !ok {
		param, ok = c.Params.Get(paramName)
		if !ok {
			return defaultValue
		}
	}

	res, err := strconv.ParseFloat(param, 64)
	if err != nil {
		return defaultValue
	}
	return res
}

// GetParamAsStringArray extracts parameter array values from query string.
// This supports multiple values query string e.g. https//some/domain?id=str1&id=str2&id=str3
func (b *BaseEndPoint) GetParamAsStringArray(c *gin.Context, paramName string) (res []string) {
	list, _ := c.GetQueryArray(paramName)
	if len(list) == 0 {
		return nil
	}
	res = make([]string, 0, len(list))
	for _, item := range list {
		if len(item) == 0 {
			continue
		}
		for part := range strings.SplitSeq(item, ",") {
			res = append(res, part)
		}
	}
	return res
}

// GetParamAsIntArray extracts parameter array values from query string.
// This supports multiple values query string e.g. https//some/domain?id=1&id=2&id=3
func (b *BaseEndPoint) GetParamAsIntArray(c *gin.Context, paramName string) (res []int) {
	params, ok := c.GetQueryArray(paramName)
	if !ok || len(params) == 0 {
		return nil
	}
	res = make([]int, 0, len(params))
	for _, p := range params {
		for str := range strings.SplitSeq(p, ",") {
			if num, err := strconv.Atoi(str); err == nil {
				res = append(res, num)
			}
		}
	}
	return res
}

// GetParamAsBool extracts parameter value from query string as bool.
func (b *BaseEndPoint) GetParamAsBool(c *gin.Context, paramName string, defaultValue bool) bool {
	str, ok := c.GetQuery(paramName)
	if !ok {
		return defaultValue
	}
	res, err := strconv.ParseBool(str)
	if err != nil {
		return defaultValue
	}
	return res
}

// GetParamAsEnum extracts parameter value from query string or path as enum.
// Enum value can be passed as its int or string value.
func (b *BaseEndPoint) GetParamAsEnum(c *gin.Context, paramName string, enum any, defaultValue int) int {
	param, ok := c.GetQuery(paramName)
	if !ok {
		param, ok = c.Params.Get(paramName)
		if !ok {
			return defaultValue
		}
	}

	if res, err := strconv.Atoi(param); err == nil {
		return res
	}
	n, err := getEnumValueFromName(enum, param)
	if err != nil {
		return defaultValue
	}
	return n
}

// GetParamAsEnumArray extracts parameter array values from query string as enums.
// This supports multiple values query string e.g. https//some/domain?id=1&id=2&id=3
func (b *BaseEndPoint) GetParamAsEnumArray(c *gin.Context, paramName string, enum any) (res []int) {
	params, _ := c.GetQueryArray(paramName)
	if len(params) == 0 {
		return nil
	}
	res = make([]int, 0, len(params))
	for _, p := range params {
		for str := range strings.SplitSeq(p, ",") {
			if len(str) == 0 {
				continue
			}
			if num, err := strconv.Atoi(str); err == nil {
				res = append(res, num)
				continue
			}
			if n, err := getEnumValueFromName(enum, str); err == nil {
				res = append(res, n)
			}
		}
	}
	return res
}

// GetParamAsTimestamp extracts parameter value from query string or path as Timestamp.
// Timestamp can be absolute (epoch milliseconds) or relative (delta from now).
func (b *BaseEndPoint) GetParamAsTimestamp(c *gin.Context, paramName string, defaultValue int) entity.Timestamp {
	param, ok := c.GetQuery(paramName)
	if !ok {
		param, ok = c.Params.Get(paramName)
		if !ok {
			return relativeToAbsoluteTime(entity.Timestamp(defaultValue))
		}
	}
	res, err := strconv.ParseInt(param, 10, 64)
	if err != nil {
		return relativeToAbsoluteTime(entity.Timestamp(defaultValue))
	}
	return relativeToAbsoluteTime(entity.Timestamp(res))
}

// getEnumValueFromName returns the int value for the named enum struct field.
func getEnumValueFromName(enum any, name string) (int, error) {
	if enum == nil {
		return 0, errEnumNotFound
	}

	ref := reflect.ValueOf(enum)
	for ref.Kind() == reflect.Pointer {
		if ref.IsNil() {
			return 0, errEnumNotFound
		}
		ref = ref.Elem()
	}
	if ref.Kind() != reflect.Struct {
		return 0, errEnumNotFound
	}
	typ := ref.Type()

	for i := 0; i < ref.NumField(); i++ {
		field := ref.Field(i)
		if !field.CanInt() {
			continue
		}
		if typ.Field(i).Name == name {
			return int(field.Int()), nil
		}
	}

	return 0, errEnumNotFound
}

// relativeToAbsoluteTime converts relative time (negative number) to absolute time.
func relativeToAbsoluteTime(input entity.Timestamp) entity.Timestamp {
	if input < 0 {
		return entity.Now() + input
	}
	return input
}

// GetPathParamAsString extracts parameter value from path as string.
func (b *BaseEndPoint) GetPathParamAsString(c *gin.Context, paramName string, defaultValue string) string {
	if val, ok := c.Params.Get(paramName); ok {
		return val
	}
	return defaultValue
}

// GetPathParamAsInt extracts parameter value from path as int.
func (b *BaseEndPoint) GetPathParamAsInt(c *gin.Context, paramName string, defaultValue int) int {
	val, ok := c.Params.Get(paramName)
	if !ok {
		return defaultValue
	}
	res, err := strconv.Atoi(val)
	if err != nil {
		return defaultValue
	}
	return res
}

// GetPathParamAsEnum extracts parameter value from path string as enum.
// Enum value can be passed as its int or string value.
func (b *BaseEndPoint) GetPathParamAsEnum(c *gin.Context, paramName string, enum any, defaultValue int) int {
	val, ok := c.Params.Get(paramName)
	if !ok {
		return defaultValue
	}
	if res, err := strconv.Atoi(val); err == nil {
		return res
	}
	n, err := getEnumValueFromName(enum, val)
	if err != nil {
		return defaultValue
	}
	return n
}
