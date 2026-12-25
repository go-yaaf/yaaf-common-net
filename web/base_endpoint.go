package web

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/go-yaaf/yaaf-common/entity"
	"github.com/go-yaaf/yaaf-common/utils/collections"

	. "github.com/go-yaaf/yaaf-common-net/model"
	"github.com/go-yaaf/yaaf-common-net/utils"
)

const (
	UNKNOWN    int = 0 // Validate both API key and access token
	APIKEY     int = 1 // Skip API key validation
	SKIP_TOKEN int = 2 // Skip access token validation only (still validates API key)
	TOKEN      int = 3 // Skip both API key and access token validation (APIKEY | SKIP_TOKEN)

	tokenContextKey = "__yaaf_token_data"
)

// BaseEndPoint is a base structure for all REST endpoints
type BaseEndPoint struct{}

// TokenFromRequest returns the access token from the X-ACCESS-TOKEN header,
// Authorization Bearer header, or token query parameter.
func TokenFromRequest(c *gin.Context) string {
	if token := c.GetHeader("X-ACCESS-TOKEN"); len(token) > 0 {
		return token
	}
	if token, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer "); ok {
		return token
	}
	token, _ := c.GetQuery("token")
	return token
}

// GetTokenData extract security token data from the request, reusing any token already parsed by middleware
func (b *BaseEndPoint) GetTokenData(c *gin.Context) *TokenData {
	if val, exists := c.Get(tokenContextKey); exists {
		if td, ok := val.(*TokenData); ok {
			return td
		}
	}
	token := TokenFromRequest(c)
	if len(token) == 0 {
		return nil
	}
	if td, err := utils.TokenUtils().ParseToken(token); err != nil {
		return nil
	} else {
		c.Set(tokenContextKey, td)
		return td
	}
}

// GetTimezoneOffset returns the value of timezone offset header in minutes
func (b *BaseEndPoint) GetTimezoneOffset(c *gin.Context) int {

	now := time.Now()
	_, offsetSeconds := now.Zone()
	localOffset := offsetSeconds / 60

	offset := c.GetHeader("X-TIMEZONE-OFFSET")
	clientOffset, err := strconv.Atoi(offset)
	if err != nil {
		return 0
	} else {
		return localOffset + clientOffset
	}
}

// ResolveRemoteIp extract remote ip from HTTP header X-Forwarded-For.
// SECURITY: X-Forwarded-For is client-controllable and trivially spoofable unless
// a trusted reverse proxy overwrites it. Do NOT use the returned value for
// security decisions (rate-limiting, allow/deny, audit trust) without validating
// your proxy chain; prefer gin's c.ClientIP() with SetTrustedProxies configured.
func (b *BaseEndPoint) ResolveRemoteIp(c *gin.Context) (ip string) {
	if ip = c.GetHeader("X-Forwarded-For"); len(ip) == 0 {
		ip = c.RemoteIP()
	}
	return
}

// GetParamAsString extract parameter value from query string as string
func (b *BaseEndPoint) GetParamAsString(c *gin.Context, paramName string, defaultValue string) string {
	// First try query params, then try path param, then return default
	if str, ok := c.GetQuery(paramName); ok {
		return strings.Trim(str, " ")
	} else if str, ok = c.Params.Get(paramName); ok {
		return strings.Trim(str, " ")
	} else {
		return defaultValue
	}
}

// GetParamAsInt extract parameter value from query string as int
func (b *BaseEndPoint) GetParamAsInt(c *gin.Context, paramName string, defaultValue int) int {

	param := ""
	// First try query params, then try path param, then return default
	if str, ok := c.GetQuery(paramName); ok {
		param = str
	} else if str, ok = c.Params.Get(paramName); ok {
		param = str
	} else {
		return defaultValue
	}

	if res, err := strconv.Atoi(param); err != nil {
		return defaultValue
	} else {
		return res
	}
}

// GetParamAsFloat extract parameter value from query string as float64
func (b *BaseEndPoint) GetParamAsFloat(c *gin.Context, paramName string, defaultValue float64) float64 {

	param := ""
	// First try query params, then try path param, then return default
	if str, ok := c.GetQuery(paramName); ok {
		param = str
	} else if str, ok = c.Params.Get(paramName); ok {
		param = str
	} else {
		return defaultValue
	}

	if res, err := strconv.ParseFloat(param, 64); err != nil {
		return defaultValue
	} else {
		return res
	}
}

// GetParamAsStringArray extract parameter array values from query string
// This supports multiple values query string e.g. https//some/domain?id=str1&id=str2&id=str3
func (b *BaseEndPoint) GetParamAsStringArray(c *gin.Context, paramName string) (res []string) {
	list, _ := c.GetQueryArray(paramName)
	for _, item := range list {
		if len(item) > 0 {
			items := strings.Split(item, ",")
			res = append(res, items...)
		}
	}
	return
}

// GetParamAsIntArray extract parameter array values from query string
// This supports multiple values query string e.g. https//some/domain?id=1&id=2&id=3
func (b *BaseEndPoint) GetParamAsIntArray(c *gin.Context, paramName string) (res []int) {
	if params, ok := c.GetQueryArray(paramName); !ok {
		return
	} else {
		for _, p := range params {
			arr := strings.Split(p, ",")
			for _, str := range arr {
				if num, err := strconv.Atoi(str); err == nil {
					res = append(res, num)
				}
			}
		}
	}
	return
}

// GetStringParamArray extract parameter array values from query string
// This supports multiple values query string e.g. https//some/domain?id=1&id=2&id=3
func (b *BaseEndPoint) getStringParamArray(c *gin.Context, paramName string) []string {
	params, _ := c.GetQueryArray(paramName)
	return params
}

// GetParamAsBool extract parameter value from query string as bool
func (b *BaseEndPoint) GetParamAsBool(c *gin.Context, paramName string, defaultValue bool) bool {
	if str, ok := c.GetQuery(paramName); !ok {
		return defaultValue
	} else {
		if res, err := strconv.ParseBool(str); err != nil {
			return defaultValue
		} else {
			return res
		}
	}
}

// GetParamAsEnum extract parameter value from query string as enum
// Enum value can be passed as it's int or string value
func (b *BaseEndPoint) GetParamAsEnum(c *gin.Context, paramName string, enum any, defaultValue int) int {

	param := ""
	// First try query params, then try path param, then return default
	if str, ok := c.GetQuery(paramName); ok {
		param = str
	} else if str, ok = c.Params.Get(paramName); ok {
		param = str
	} else {
		return defaultValue
	}

	if res, err := strconv.Atoi(param); err != nil {
		// try enum string
		if n, e := getEnumValueFromName(enum, param); e != nil {
			return defaultValue
		} else {
			return n
		}
	} else {
		return res
	}
}

// GetParamAsEnumArray Extract parameter array values from query string as enums
// This supports multiple values query string e.g. https//some/domain?id=1&id=2&id=3
func (b *BaseEndPoint) GetParamAsEnumArray(c *gin.Context, paramName string, enum interface{}) (res []int) {
	params, _ := c.GetQueryArray(paramName)
	for _, p := range params {
		arr := strings.Split(p, ",")

		for _, str := range arr {
			if len(str) == 0 {
				continue
			}
			if num, err := strconv.Atoi(str); err != nil {
				// try enum string
				if n, e := getEnumValueFromName(enum, str); e == nil {
					res = append(res, n)
				}
			} else {
				res = append(res, num)
			}
		}
	}
	return
}

// GetParamAsTimestamp extract parameter value from query string as Timestamp
// Timestamp can be absolute (epoch milliseconds) or relative (delta from now)
func (b *BaseEndPoint) GetParamAsTimestamp(c *gin.Context, paramName string, defaultValue int) entity.Timestamp {

	param := ""
	// First try query params, then try path param, then return default
	if str, ok := c.GetQuery(paramName); ok {
		param = str
	} else if str, ok = c.Params.Get(paramName); ok {
		param = str
	} else {
		return relativeToAbsoluteTime(entity.Timestamp(defaultValue))
	}
	if res, err := strconv.ParseInt(param, 10, 64); err != nil {
		return relativeToAbsoluteTime(entity.Timestamp(defaultValue))
	} else {
		// convert relative to absolute time
		return relativeToAbsoluteTime(entity.Timestamp(res))
	}
}

// Get enum int value from enum name
func getEnumValueFromName(enum any, name string) (result int, err error) {
	if enum == nil {
		return 0, fmt.Errorf("not found")
	}

	ref := reflect.ValueOf(enum)
	for ref.Kind() == reflect.Pointer {
		if ref.IsNil() {
			return 0, fmt.Errorf("not found")
		}
		ref = ref.Elem()
	}
	if ref.Kind() != reflect.Struct {
		return 0, fmt.Errorf("not found")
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

	return 0, fmt.Errorf("not found")
}

// Get enum int value from enum name
func getEnumValuesFromNames(enum any, values []string) []int {
	result := make([]int, 0)
	if enum == nil {
		return result
	}

	ref := reflect.ValueOf(enum)
	for ref.Kind() == reflect.Pointer {
		if ref.IsNil() {
			return result
		}
		ref = ref.Elem()
	}
	if ref.Kind() != reflect.Struct {
		return result
	}
	typ := ref.Type()

	for i := 0; i < ref.NumField(); i++ {
		field := ref.Field(i)
		if !field.CanInt() {
			continue
		}
		if collections.Include(values, typ.Field(i).Name) {
			result = append(result, int(field.Int()))
		}
	}

	return result
}

// Convert relative time (0 or negative number) to absolute time
// If time is provided as 0 or negative number, it is considered as relative time in milliseconds
func relativeToAbsoluteTime(input entity.Timestamp) entity.Timestamp {
	if input < 0 {
		return entity.Now() + input
	} else {
		return input
	}
}

// GetPathParamAsString extract parameter value from path as string
func (b *BaseEndPoint) GetPathParamAsString(c *gin.Context, paramName string, defaultValue string) string {
	if val, ok := c.Params.Get(paramName); ok {
		return val
	} else {
		return defaultValue
	}
}

// GetPathParamAsInt extract parameter value from path as int
func (b *BaseEndPoint) GetPathParamAsInt(c *gin.Context, paramName string, defaultValue int) int {
	if val, ok := c.Params.Get(paramName); ok {
		if res, err := strconv.Atoi(val); err != nil {
			return defaultValue
		} else {
			return res
		}
	} else {
		return defaultValue
	}
}

// GetPathParamAsEnum extract parameter value from path string as enum
// Enum value can be passed as it's int or string value
func (b *BaseEndPoint) GetPathParamAsEnum(c *gin.Context, paramName string, enum any, defaultValue int) int {

	if val, ok := c.Params.Get(paramName); !ok {
		return defaultValue
	} else {
		if res, err := strconv.Atoi(val); err != nil {
			if n, e := getEnumValueFromName(enum, val); e != nil {
				return defaultValue
			} else {
				return n
			}
		} else {
			return res
		}
	}
}
