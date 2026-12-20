package mrbvm

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"
)

type timeData struct {
	value time.Time
}

func (s *State) installTimeClass() {
	class := s.TimeClass
	includeModule(class, s.ComparableClass)
	class.ensureClassMethods()["now"] = &method{owner: class, name: "now", native: func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return s.newTimeValue(s.now()), nil
	}}
	class.ensureClassMethods()["at"] = &method{owner: class, name: "at", native: func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) < 1 || len(args) > 2 {
			return Nil, argumentCountError(s, len(args), "1..2")
		}
		var secFloat float64
		var secInt int64
		hasFrac := false
		floatSeconds := func(v Value) (float64, error) {
			switch v.Kind() {
			case KindInt:
				return float64(v.Int()), nil
			case KindBigInt:
				bi, _ := v.BigInt()
				if !bi.IsInt64() {
					return 0, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, "time out of range")}
				}
				return float64(bi.Int64()), nil
			case KindFloat:
				f := v.Float()
				if math.IsNaN(f) || math.IsInf(f, 0) {
					msg := "NaN"
					if math.IsInf(f, 1) {
						msg = "Infinity"
					} else if math.IsInf(f, -1) {
						msg = "-Infinity"
					}
					return 0, &unwindSignal{kind: unwindException, value: newException(s.FloatDomainErrorClass, msg)}
				}
				return f, nil
			}
			if rat, ok := rationalOf(v); ok {
				f, _ := rat.Float64()
				return f, nil
			}
			return 0, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "can't convert into time")}
		}
		if args[0].Kind() == KindInt {
			secInt = args[0].Int()
		} else {
			f, err := floatSeconds(args[0])
			if err != nil {
				return Nil, err
			}
			secFloat = f
			hasFrac = true
		}
		var nanos int64
		if hasFrac {
			whole := math.Floor(secFloat)
			secInt = int64(whole)
			nanos = int64(math.Round((secFloat - whole) * 1e9))
		}
		if len(args) == 2 {
			usecVal := args[1]
			if usecVal.Kind() == KindFloat {
				f := usecVal.Float()
				if math.IsNaN(f) || math.IsInf(f, 0) {
					msg := "NaN"
					if math.IsInf(f, 1) {
						msg = "Infinity"
					} else if math.IsInf(f, -1) {
						msg = "-Infinity"
					}
					return Nil, &unwindSignal{kind: unwindException, value: newException(s.FloatDomainErrorClass, msg)}
				}
				nanos += int64(math.Round(f * 1e3))
			} else if usecVal.Kind() == KindInt {
				nanos += usecVal.Int() * 1e3
			} else if rat, ok := rationalOf(usecVal); ok {
				f, _ := rat.Float64()
				nanos += int64(math.Round(f * 1e3))
			} else {
				return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "can't convert into time")}
			}
		}
		secInt += nanos / 1e9
		nanos %= 1e9
		if nanos < 0 {
			secInt--
			nanos += 1e9
		}
		return s.newTimeValue(time.Unix(secInt, nanos)), nil
	}}
	timeFromArgs := func(args []Value, loc *time.Location) (Value, error) {
		if len(args) < 1 || len(args) > 7 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, "wrong number of arguments")}
		}
		toInt := func(v Value) (int, error) {
			if v.Kind() == KindInt {
				return int(v.Int()), nil
			}
			if v.Kind() == KindBigInt {
				bi, _ := v.BigInt()
				if bi.IsInt64() {
					return int(bi.Int64()), nil
				}
			}
			if v.Kind() == KindFloat {
				return int(v.Float()), nil
			}
			return 0, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion into Integer")}
		}
		year, err := toInt(args[0])
		if err != nil {
			return Nil, err
		}
		mon := 1
		day := 1
		hour, min, sec, usec := 0, 0, 0, 0
		if len(args) > 1 {
			mon, err = toInt(args[1])
			if err != nil {
				return Nil, err
			}
		}
		if len(args) > 2 {
			day, err = toInt(args[2])
			if err != nil {
				return Nil, err
			}
		}
		if len(args) > 3 {
			hour, err = toInt(args[3])
			if err != nil {
				return Nil, err
			}
		}
		if len(args) > 4 {
			min, err = toInt(args[4])
			if err != nil {
				return Nil, err
			}
		}
		if len(args) > 5 {
			sec, err = toInt(args[5])
			if err != nil {
				return Nil, err
			}
		}
		if len(args) > 6 {
			usec, err = toInt(args[6])
			if err != nil {
				return Nil, err
			}
		}
		return s.newTimeValue(time.Date(year, time.Month(mon), day, hour, min, sec, usec*1000, loc)), nil
	}
	class.ensureClassMethods()["gm"] = &method{owner: class, name: "gm", native: func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return timeFromArgs(args, time.UTC)
	}}
	class.ensureClassMethods()["utc"] = &method{owner: class, name: "utc", native: func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return timeFromArgs(args, time.UTC)
	}}
	class.ensureClassMethods()["local"] = &method{owner: class, name: "local", native: func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return timeFromArgs(args, time.Local)
	}}
	class.ensureClassMethods()["mktime"] = &method{owner: class, name: "mktime", native: func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		return timeFromArgs(args, time.Local)
	}}

	class.define("to_i", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if data, ok := timeOf(self); ok {
			return IntValue(data.value.Unix()), nil
		}
		return Nil, nil
	})
	class.define("to_f", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if data, ok := timeOf(self); ok {
			return FloatValue(float64(data.value.UnixNano()) / 1e9), nil
		}
		return Nil, nil
	})
	class.define("to_s", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if data, ok := timeOf(self); ok {
			return StringValue(data.value.Format("2006-01-02 15:04:05 MST")), nil
		}
		return Nil, nil
	})
	class.define("inspect", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if data, ok := timeOf(self); ok {
			return StringValue(data.value.Format("2006-01-02 15:04:05 -0700")), nil
		}
		return Nil, nil
	})
	class.define("year", timeComponent(func(t time.Time) int64 { return int64(t.Year()) }))
	class.define("month", timeComponent(func(t time.Time) int64 { return int64(t.Month()) }))
	class.define("mon", timeComponent(func(t time.Time) int64 { return int64(t.Month()) }))
	class.define("day", timeComponent(func(t time.Time) int64 { return int64(t.Day()) }))
	class.define("mday", timeComponent(func(t time.Time) int64 { return int64(t.Day()) }))
	class.define("hour", timeComponent(func(t time.Time) int64 { return int64(t.Hour()) }))
	class.define("min", timeComponent(func(t time.Time) int64 { return int64(t.Minute()) }))
	class.define("sec", timeComponent(func(t time.Time) int64 { return int64(t.Second()) }))
	class.define("usec", timeComponent(func(t time.Time) int64 { return int64(t.Nanosecond() / 1000) }))
	class.define("nsec", timeComponent(func(t time.Time) int64 { return int64(t.Nanosecond()) }))
	class.define("tv_nsec", timeComponent(func(t time.Time) int64 { return int64(t.Nanosecond()) }))
	class.define("wday", timeComponent(func(t time.Time) int64 { return int64(t.Weekday()) }))
	class.define("yday", timeComponent(func(t time.Time) int64 { return int64(t.YearDay()) }))
	class.define("utc?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if data, ok := timeOf(self); ok {
			name, offset := data.value.Zone()
			return BoolValue(name == "UTC" && offset == 0), nil
		}
		return False, nil
	})
	class.define("gmt?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if data, ok := timeOf(self); ok {
			name, offset := data.value.Zone()
			return BoolValue(name == "UTC" && offset == 0), nil
		}
		return False, nil
	})
	class.define("dst?", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data, ok := timeOf(self)
		if !ok {
			return False, nil
		}
		name, offset := data.value.Zone()
		if name == "UTC" && offset == 0 {
			return False, nil
		}
		year := data.value.Year()
		jan := time.Date(year, 1, 1, 0, 0, 0, 0, data.value.Location())
		jul := time.Date(year, 7, 1, 0, 0, 0, 0, data.value.Location())
		_, janOff := jan.Zone()
		_, julOff := jul.Zone()
		if janOff == julOff {
			return False, nil
		}
		_, stdOff := jan.Zone()
		if julOff < janOff {
			stdOff = julOff
		}
		return BoolValue(offset != stdOff), nil
	})
	class.define("asctime", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if data, ok := timeOf(self); ok {
			return StringValue(data.value.Format("Mon Jan _2 15:04:05 2006")), nil
		}
		return Nil, nil
	})
	class.define("ctime", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if data, ok := timeOf(self); ok {
			return StringValue(data.value.Format("Mon Jan _2 15:04:05 2006")), nil
		}
		return Nil, nil
	})
	class.define("getgm", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if data, ok := timeOf(self); ok {
			return s.newTimeValue(data.value.UTC()), nil
		}
		return Nil, nil
	})
	class.define("getutc", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if data, ok := timeOf(self); ok {
			return s.newTimeValue(data.value.UTC()), nil
		}
		return Nil, nil
	})
	class.define("gmtime", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if data, ok := timeOf(self); ok {
			data.value = data.value.UTC()
		}
		return self, nil
	})
	class.define("utc", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if data, ok := timeOf(self); ok {
			data.value = data.value.UTC()
		}
		return self, nil
	})
	class.define("getlocal", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if data, ok := timeOf(self); ok {
			return s.newTimeValue(data.value.In(time.Local)), nil
		}
		return Nil, nil
	})
	class.define("localtime", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if data, ok := timeOf(self); ok {
			data.value = data.value.In(time.Local)
		}
		return self, nil
	})
	class.define("utc_offset", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if data, ok := timeOf(self); ok {
			_, offset := data.value.Zone()
			return IntValue(int64(offset)), nil
		}
		return Nil, nil
	})
	class.define("gmt_offset", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if data, ok := timeOf(self); ok {
			_, offset := data.value.Zone()
			return IntValue(int64(offset)), nil
		}
		return Nil, nil
	})
	class.define("gmtoff", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if data, ok := timeOf(self); ok {
			_, offset := data.value.Zone()
			return IntValue(int64(offset)), nil
		}
		return Nil, nil
	})
	class.define("zone", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if data, ok := timeOf(self); ok {
			name, _ := data.value.Zone()
			return StringValue(name), nil
		}
		return Nil, nil
	})
	for _, day := range []struct {
		name string
		day  time.Weekday
	}{
		{"sunday?", time.Sunday}, {"monday?", time.Monday}, {"tuesday?", time.Tuesday},
		{"wednesday?", time.Wednesday}, {"thursday?", time.Thursday},
		{"friday?", time.Friday}, {"saturday?", time.Saturday},
	} {
		day := day
		class.define(day.name, func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
			if data, ok := timeOf(self); ok {
				return BoolValue(data.value.Weekday() == day.day), nil
			}
			return False, nil
		})
	}
	class.define("==", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if len(args) != 1 {
			return False, nil
		}
		left, leftOK := timeOf(self)
		right, rightOK := timeOf(args[0])
		return BoolValue(leftOK && rightOK && left.value.Equal(right.value)), nil
	})
	class.define("strftime", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data, ok := timeOf(self)
		if !ok {
			return Nil, nil
		}
		if len(args) != 1 {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.ArgumentErrorClass, fmt.Sprintf("wrong number of arguments (given %d, expected 1)", len(args)))}
		}
		if args[0].Kind() != KindString {
			return Nil, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "no implicit conversion of "+s.classOf(args[0]).name+" into String")}
		}
		return StringValue(strftime(data.value, args[0].String())), nil
	})
	timeSecondsArg := func(v Value) (time.Duration, error) {
		switch v.Kind() {
		case KindInt:
			return time.Duration(v.Int()) * time.Second, nil
		case KindBigInt:
			bi, _ := v.BigInt()
			if !bi.IsInt64() {
				return 0, &unwindSignal{kind: unwindException, value: newException(s.RangeErrorClass, "time out of range")}
			}
			return time.Duration(bi.Int64()) * time.Second, nil
		case KindFloat:
			f := v.Float()
			if math.IsNaN(f) || math.IsInf(f, 0) {
				msg := "NaN"
				if math.IsInf(f, 1) {
					msg = "Infinity"
				} else if math.IsInf(f, -1) {
					msg = "-Infinity"
				}
				return 0, &unwindSignal{kind: unwindException, value: newException(s.FloatDomainErrorClass, msg)}
			}
			return time.Duration(math.Round(f * 1e9)), nil
		}
		if rat, ok := rationalOf(v); ok {
			f, _ := rat.Float64()
			return time.Duration(math.Round(f * 1e9)), nil
		}
		return 0, &unwindSignal{kind: unwindException, value: newException(s.TypeErrorClass, "can't convert into time")}
	}
	class.define("+", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data, ok := timeOf(self)
		if !ok || len(args) != 1 {
			return Nil, nil
		}
		d, err := timeSecondsArg(args[0])
		if err != nil {
			return Nil, err
		}
		return s.newTimeValue(data.value.Add(d)), nil
	})
	class.define("-", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data, ok := timeOf(self)
		if !ok || len(args) != 1 {
			return Nil, nil
		}
		if other, ok := timeOf(args[0]); ok {
			return FloatValue(data.value.Sub(other.value).Seconds()), nil
		}
		d, err := timeSecondsArg(args[0])
		if err != nil {
			return Nil, err
		}
		return s.newTimeValue(data.value.Add(-d)), nil
	})
	class.define("<=>", func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		data, ok := timeOf(self)
		if !ok || len(args) != 1 {
			return Nil, nil
		}
		other, ok := timeOf(args[0])
		if !ok {
			return Nil, nil
		}
		switch {
		case data.value.Before(other.value):
			return IntValue(-1), nil
		case data.value.After(other.value):
			return IntValue(1), nil
		default:
			return IntValue(0), nil
		}
	})
}

func (s *State) newTimeValue(value time.Time) Value {
	return ObjectValue(&Object{class: s.TimeClass, data: &timeData{value: value}})
}

func timeOf(value Value) (*timeData, bool) {
	if value.obj == nil {
		return nil, false
	}
	data, ok := value.obj.data.(*timeData)
	return data, ok
}

func timeComponent(fn func(time.Time) int64) NativeFunc {
	return func(ctx context.Context, self Value, args []Value, kw Value, block Value) (Value, error) {
		if data, ok := timeOf(self); ok {
			return IntValue(fn(data.value)), nil
		}
		return Nil, nil
	}
}

func strftime(value time.Time, format string) string {
	var builder strings.Builder
	for i := 0; i < len(format); i++ {
		if format[i] != '%' || i+1 >= len(format) {
			builder.WriteByte(format[i])
			continue
		}
		i++
		switch format[i] {
		case 'Y':
			builder.WriteString(fmt.Sprintf("%04d", value.Year()))
		case 'y':
			builder.WriteString(fmt.Sprintf("%02d", value.Year()%100))
		case 'm':
			builder.WriteString(fmt.Sprintf("%02d", int(value.Month())))
		case 'd':
			builder.WriteString(fmt.Sprintf("%02d", value.Day()))
		case 'e':
			builder.WriteString(fmt.Sprintf("%2d", value.Day()))
		case 'H':
			builder.WriteString(fmt.Sprintf("%02d", value.Hour()))
		case 'M':
			builder.WriteString(fmt.Sprintf("%02d", value.Minute()))
		case 'S':
			builder.WriteString(fmt.Sprintf("%02d", value.Second()))
		case 'L':
			builder.WriteString(fmt.Sprintf("%03d", value.Nanosecond()/1e6))
		case 'N':
			builder.WriteString(fmt.Sprintf("%09d", value.Nanosecond()))
		case 'z':
			builder.WriteString(value.Format("-0700"))
		case 'Z':
			name, _ := value.Zone()
			builder.WriteString(name)
		case 'a':
			builder.WriteString(value.Format("Mon"))
		case 'A':
			builder.WriteString(value.Format("Monday"))
		case 'b':
			builder.WriteString(value.Format("Jan"))
		case 'B':
			builder.WriteString(value.Format("January"))
		case 'j':
			builder.WriteString(fmt.Sprintf("%03d", value.YearDay()))
		case 'p':
			if value.Hour() < 12 {
				builder.WriteString("AM")
			} else {
				builder.WriteString("PM")
			}
		case 'w':
			builder.WriteString(fmt.Sprintf("%d", int(value.Weekday())))
		case '%':
			builder.WriteByte('%')
		default:
			builder.WriteByte('%')
			builder.WriteByte(format[i])
		}
	}
	return builder.String()
}
