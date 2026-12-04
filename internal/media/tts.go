package media

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

var (
	ttsMu    sync.Mutex
	ttsCache = make(map[string][]byte)
)

// SynthesizeGreetingPCMU renders text into 8kHz PCMU audio using the host OS's local
// speech synthesis engine, caching both the WAV file and decoded PCMU bytes.
func SynthesizeGreetingPCMU(cacheKey, text string) ([]byte, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, fmt.Errorf("empty TTS text")
	}
	sum := sha256.Sum256([]byte(text))
	hash := hex.EncodeToString(sum[:8])
	memKey := cacheKey + ":" + hash

	ttsMu.Lock()
	if cached, ok := ttsCache[memKey]; ok {
		ttsMu.Unlock()
		return cached, nil
	}
	ttsMu.Unlock()

	cacheDir := "tts_cache"
	_ = os.MkdirAll(cacheDir, 0o755)
	wavPath := filepath.Join(cacheDir, fmt.Sprintf("%s_%s.wav", sanitizeCacheKey(cacheKey), hash))

	if _, err := os.Stat(wavPath); err != nil {
		if synthErr := synthesizeLocalWAV(text, wavPath); synthErr != nil {
			return nil, synthErr
		}
	}

	pcmu, err := LoadWAVAsPCMU(wavPath)
	if err != nil {
		return nil, err
	}

	ttsMu.Lock()
	ttsCache[memKey] = pcmu
	ttsMu.Unlock()
	return pcmu, nil
}

func synthesizeLocalWAV(text, outPath string) error {
	absOut, err := filepath.Abs(outPath)
	if err != nil {
		absOut = outPath
	}
	switch runtime.GOOS {
	case "windows":
		ps := `Add-Type -AssemblyName System.Speech; ` +
			`$s = New-Object System.Speech.Synthesis.SpeechSynthesizer; ` +
			`$fmt = New-Object System.Speech.AudioFormat.SpeechAudioFormatInfo(8000, [System.Speech.AudioFormat.AudioBitsPerSample]::Sixteen, [System.Speech.AudioFormat.AudioChannel]::Mono); ` +
			`$s.SetOutputToWaveFile($env:SIDEBAND_TTS_OUT, $fmt); ` +
			`$s.Speak($env:SIDEBAND_TTS_TEXT); ` +
			`$s.Dispose()`
		cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", ps)
		cmd.Env = append(os.Environ(),
			"SIDEBAND_TTS_OUT="+absOut,
			"SIDEBAND_TTS_TEXT="+text,
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("windows tts failed: %w (%s)", err, strings.TrimSpace(string(out)))
		}
		return nil
	case "darwin":
		if _, err := exec.LookPath("say"); err == nil {
			cmd := exec.Command("say", "-o", absOut, "--data-format=LEI16@8000", text)
			if out, err := cmd.CombinedOutput(); err != nil {
				return fmt.Errorf("macOS say failed: %w (%s)", err, strings.TrimSpace(string(out)))
			}
			return nil
		}
	default:
		for _, bin := range []string{"espeak-ng", "espeak"} {
			if _, err := exec.LookPath(bin); err == nil {
				cmd := exec.Command(bin, "-w", absOut, text)
				if out, err := cmd.CombinedOutput(); err != nil {
					return fmt.Errorf("%s failed: %w (%s)", bin, err, strings.TrimSpace(string(out)))
				}
				return nil
			}
		}
	}
	return fmt.Errorf("no local TTS engine available on %s", runtime.GOOS)
}

func sanitizeCacheKey(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "greeting"
	}
	return b.String()
}
