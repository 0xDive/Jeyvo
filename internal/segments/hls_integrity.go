package segments

import (
	"errors"
	"fmt"
)

var ErrCorruptSegment = errors.New("повреждённый HLS сегмент")

func IsADTS(data []byte) bool { return len(data) >= 2 && data[0] == 0xff && (data[1]&0xf0) == 0xf0 }

func ValidateTransportSegment(data []byte) error {
	const size = 188
	if len(data) == 0 || len(data)%size != 0 {
		return fmt.Errorf("%w: TS требует целые пакеты по 188 байт (получено %d)", ErrCorruptSegment, len(data))
	}
	last := make(map[uint16]uint8)
	for at := 0; at < len(data); at += size {
		p := data[at : at+size]
		if p[0] != 0x47 {
			return fmt.Errorf("%w: потеря TS-синхронизации в байте %d", ErrCorruptSegment, at)
		}
		if p[1]&0x80 != 0 {
			return fmt.Errorf("%w: transport_error_indicator в пакете %d", ErrCorruptSegment, at/size)
		}
		pid := uint16(p[1]&0x1f)<<8 | uint16(p[2])
		mode := (p[3] >> 4) & 3
		if mode == 0 {
			return fmt.Errorf("%w: запрещённый adaptation_field_control в пакете %d", ErrCorruptSegment, at/size)
		}
		position := 4
		discontinuity := false
		if mode&2 != 0 {
			adapt := int(p[4])
			position += 1 + adapt
			if position > size {
				return fmt.Errorf("%w: неверное поле адаптации TS, пакет %d", ErrCorruptSegment, at/size)
			}
			if adapt > 0 {
				discontinuity = p[5]&0x80 != 0
			}
		}
		if pid == 0x1fff || pid < 0x20 || pid == 0x1000 || mode&1 == 0 || position == size {
			continue
		}
		cc := p[3] & 0x0f
		if prev, ok := last[pid]; ok && !discontinuity && cc != (prev+1)&0x0f {
			return fmt.Errorf("%w: потеря/дублирование TS пакета PID %d, ожидаемый CC %d, получен %d (пакет %d)", ErrCorruptSegment, pid, (prev+1)&0x0f, cc, at/size)
		}
		last[pid] = cc
	}
	return nil
}
