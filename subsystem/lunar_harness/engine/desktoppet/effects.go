package desktoppet

// effects.go 桌宠交互动效：点击星屑、放下尘雾、回复星屑、语音音符。
// 仅做内存粒子计算与预乘 BGRA 叠加，不写资源、不依赖外部库；坐标相对桌宠方框。

import (
	"math"
	"time"
)

type petEffectKind int

const (
	petEffectClick petEffectKind = iota
	petEffectReminder
	petEffectSpeak
	petEffectDrop
	petEffectReply
)

type effectParticle struct {
	x, y    float64
	vx, vy  float64
	gravity float64
	birthMS int64
	lifeMS  int
	size    float64
	alpha   float64
	r, g, b uint8
	shape   int // 0 圆, 1 星屑菱形, 2 心形
}

type petEffectSystem struct {
	particles []effectParticle
	rng       uint64
}

func newPetEffectSystem() *petEffectSystem {
	return &petEffectSystem{rng: 0x9E3779B97F4A7C15}
}

func (e *petEffectSystem) nextRandom() uint64 {
	x := e.rng
	x ^= x << 13
	x ^= x >> 7
	x ^= x << 17
	if x == 0 {
		x = 0x9E3779B97F4A7C15
	}
	e.rng = x
	return x
}

func (e *petEffectSystem) reset() {
	e.particles = nil
	e.rng = 0x9E3779B97F4A7C15
}

func (e *petEffectSystem) spawn(x, y, vx, vy, gravity float64, nowMS int64, lifeMS int, size, alpha float64,
	r, g, b uint8, shape int) {
	if lifeMS < 60 {
		lifeMS = 60
	}
	if size < 1 {
		size = 1
	}
	if alpha < 0 {
		alpha = 0
	}
	if alpha > 1 {
		alpha = 1
	}
	e.particles = append(e.particles, effectParticle{
		x: x, y: y, vx: vx, vy: vy, gravity: gravity,
		birthMS: nowMS, lifeMS: lifeMS, size: size, alpha: alpha,
		r: r, g: g, b: b, shape: shape,
	})
}

// trigger 触发一类粒子动效。
func (e *petEffectSystem) trigger(kind petEffectKind, nowMS int64, petPx int) {
	const pi = 3.14159265358979323846
	cx := float64(petPx) * 0.5
	cy := float64(petPx) * 0.45
	unit := float64(petPx) / 160.0
	rand01 := func() float64 {
		return float64(e.nextRandom()%10000) / 10000.0
	}
	switch kind {
	case petEffectClick:
		const count = 7
		for i := 0; i < count; i++ {
			angle := (float64(i)/count)*2*pi + rand01()*0.4
			speed := (50 + rand01()*55) * unit
			shape := 0
			if i%3 == 0 {
				shape = 1
			}
			e.spawn(cx+math.Cos(angle)*8*unit, cy+math.Sin(angle)*8*unit,
				math.Cos(angle)*speed, math.Sin(angle)*speed-18*unit, 40*unit,
				nowMS, 380+int(rand01()*220), (2.4+rand01()*2.2)*unit, 0.95,
				255, uint8(182+(i%2)*40), uint8(206-(i%2)*50), shape)
		}
	case petEffectReminder:
		const count = 12
		for i := 0; i < count; i++ {
			angle := -pi*0.95 + (float64(i)/(count-1))*pi*0.9
			speed := (58 + rand01()*80) * unit
			shape := 0
			switch i % 3 {
			case 0:
				shape = 2
			case 1:
				shape = 1
			}
			e.spawn(cx+math.Cos(angle)*12*unit, cy+math.Sin(angle)*12*unit,
				math.Cos(angle)*speed*0.7, math.Sin(angle)*speed, 65*unit,
				nowMS, 620+int(rand01()*480), (2.8+rand01()*2.8)*unit, 1.0,
				uint8(240+(i%2)*15), uint8(150+(i%3)*30), uint8(190-(i%2)*60), shape)
		}
	case petEffectSpeak:
		const count = 6
		for i := 0; i < count; i++ {
			shape := 0
			if i%2 == 0 {
				shape = 1
			}
			e.spawn(cx+(rand01()-0.5)*46*unit, cy-12*unit,
				(rand01()-0.5)*26*unit, -(55+rand01()*55)*unit, -20*unit,
				nowMS, 760+int(rand01()*380), (2.2+rand01()*2.0)*unit, 0.9,
				118, uint8(176+(i%2)*36), 235, shape)
		}
	case petEffectDrop:
		const count = 5
		for i := 0; i < count; i++ {
			side := 1.0
			if i%2 == 0 {
				side = -1.0
			}
			speed := (32 + rand01()*38) * unit
			e.spawn(cx+(rand01()-0.5)*30*unit, float64(petPx)*0.8,
				side*speed, -(8+rand01()*22)*unit, 30*unit,
				nowMS, 300+int(rand01()*180), (4.0+rand01()*3.0)*unit, 0.55,
				210, 218, 230, 0)
		}
	case petEffectReply:
		const count = 5
		for i := 0; i < count; i++ {
			angle := -pi*0.85 + (float64(i)/(count-1))*pi*0.7
			speed := (42 + rand01()*40) * unit
			shape := 0
			if i%2 == 0 {
				shape = 1
			}
			e.spawn(cx, cy-8*unit, math.Cos(angle)*speed, math.Sin(angle)*speed, 35*unit,
				nowMS, 420+int(rand01()*220), (2.4+rand01()*2.0)*unit, 0.9,
				255, 208, 122, shape)
		}
	}
}

// update 移除过期粒子；返回是否还有活动粒子。
func (e *petEffectSystem) update(nowMS int64) bool {
	if len(e.particles) == 0 {
		return false
	}
	filtered := e.particles[:0]
	for _, p := range e.particles {
		if nowMS >= p.birthMS+int64(p.lifeMS) {
			continue
		}
		filtered = append(filtered, p)
	}
	e.particles = filtered
	return len(e.particles) > 0
}

func (e *petEffectSystem) active() bool {
	return len(e.particles) > 0
}

// renderPremul 把粒子叠加到已预乘的 BGRA 位图（宽高 = size，大小 = size*size*4）。
func (e *petEffectSystem) renderPremul(pixels []byte, size int, nowMS int64) {
	if len(pixels) == 0 || size <= 0 {
		return
	}
	limit := size
	if limit > size {
		limit = size
	}
	for _, p := range e.particles {
		if nowMS < p.birthMS {
			continue
		}
		elapsed := nowMS - p.birthMS
		if elapsed >= int64(p.lifeMS) {
			continue
		}
		t := float64(elapsed) / float64(p.lifeMS)
		dt := float64(elapsed) / 1000.0
		x := p.x + p.vx*dt
		y := p.y + p.vy*dt + 0.5*p.gravity*dt*dt
		fade := (1 - t) * 1.45
		if fade < 0 {
			fade = 0
		}
		if fade > 1 {
			fade = 1
		}
		alpha := p.alpha * fade
		partSize := p.size * (1 - 0.25*t)
		if partSize < 0.5 {
			partSize = 0.5
		}
		r := int(math.Ceil(partSize))
		fx := int(math.Floor(x))
		fy := int(math.Floor(y))
		for yy := fy - r; yy <= fy+r; yy++ {
			if yy < 0 || yy >= limit || yy >= size {
				continue
			}
			for xx := fx - r; xx <= fx+r; xx++ {
				if xx < 0 || xx >= limit || xx >= size {
					continue
				}
				dx := float64(xx) + 0.5 - x
				dy := float64(yy) + 0.5 - y
				cover := 0.0
				switch p.shape {
				case 1:
					diamond := (math.Abs(dx) + math.Abs(dy)) / partSize
					cover = 1 - diamond
				case 2:
					scale := partSize * 1.9
					if scale < 0.5 {
						scale = 0.5
					}
					hx := dx / scale
					hy := -dy/scale + 0.15
					h := hx*hx + hy*hy - 1
					if h*h*h-hx*hx*hy*hy*hy <= 0 {
						cover = 1
					}
				default:
					dist := math.Sqrt(dx*dx+dy*dy) / partSize
					cover = 1 - dist
				}
				if cover <= 0 {
					continue
				}
				if cover > 1 {
					cover = 1
				}
				sa := alpha * math.Min(1, cover*1.4)
				if sa <= 0.001 {
					continue
				}
				off := (yy*size + xx) * 4
				// 预乘源色叠加到预乘目标色。
				sr := float64(p.r) * sa
				sg := float64(p.g) * sa
				sb := float64(p.b) * sa
				inv := 1 - sa
				dstB := float64(pixels[off+0])
				dstG := float64(pixels[off+1])
				dstR := float64(pixels[off+2])
				dstA := float64(pixels[off+3])
				pixels[off+0] = clampByte(sb + dstB*inv)
				pixels[off+1] = clampByte(sg + dstG*inv)
				pixels[off+2] = clampByte(sr + dstR*inv)
				pixels[off+3] = clampByte(sa*255 + dstA*inv)
			}
		}
	}
}

func clampByte(v float64) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

// nowMillis 当前毫秒时间戳（与行为状态机、粒子动效共用）。
func nowMillis() int64 {
	return time.Now().UnixMilli()
}

// currentDayIndex 本地日期序号（用于按键回显每日上限重置）。
func currentDayIndex() int32 {
	y, m, d := time.Now().Date()
	return int32(y*10000 + int(m)*100 + d)
}
