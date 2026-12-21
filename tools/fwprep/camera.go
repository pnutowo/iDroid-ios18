// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/blacktop/go-plist"
)

type cameraLens struct {
	Width, Height                       int
	PixelSize, FocalLength, LensFNumber *float64
	HasAutoFocus                        *bool
}

// The phone's capture profile (board D27). The guest provider reads this path on every device.
const cameraProfile = "System/Library/PrivateFrameworks/CMCapture.framework/N841/AVCaptureSession.plist"

// The iPad's (iPad14,1, board J310), which CMCapture itself reads there.
const padCameraProfile = "System/Library/PrivateFrameworks/CMCapture.framework/J310/AVCaptureSession.plist"

// The lens names the app's inventory uses, and what the guest provider makes of each: the stream
// byte its open of the kernel's device sends the app (iDroidStream) and the Fig port type its
// stream answers (iDroidPortType). "Back Ultra Wide Camera" is the back camera at its widest zoom
// ratio (the app's CameraLink.widestZoom); its D27 device is the profile's ultra wide one.
const ultraWideCamera = "Back Ultra Wide Camera"

// An iPad's only front camera (Center Stage), which becomes the "Front Camera".
const padFrontCamera = "Front Ultra Wide Camera"

var cameraLensKinds = map[string]struct {
	stream int
	port   string
}{
	"Back Camera":   {5, "PortTypeBack"},
	ultraWideCamera: {6, "PortTypeBackSuperWide"},
	"Front Camera":  {7, "PortTypeFront"},
}

// profileLensName is the inventory's name of the D27 profile device `unique`, or "" for none: the
// wide lenses by their own names, and the ultra wide one by any name that says so.
func profileLensName(unique string) string {
	switch unique {
	case "Back Camera", "Front Camera", ultraWideCamera:
		return unique
	}
	folded := strings.ToLower(strings.ReplaceAll(unique, " ", ""))
	if strings.HasPrefix(folded, "back") && (strings.Contains(folded, "ultrawide") || strings.Contains(folded, "superwide")) &&
		!strings.Contains(folded, "dual") && !strings.Contains(folded, "triple") {
		return ultraWideCamera
	}
	return ""
}

func cameraCmd(args []string) error {
	if len(args) != 3 {
		return fmt.Errorf("camera needs ROOT PROVIDER CAPABILITIES.json")
	}
	var lenses map[string]cameraLens
	inventory, err := os.ReadFile(args[2])
	if err != nil {
		return err
	}
	if err := json.Unmarshal(inventory, &lenses); err != nil {
		return err
	}
	for name, lens := range lenses {
		if _, known := cameraLensKinds[name]; !known || lens.Width <= 0 || lens.Height <= 0 ||
			lens.Width > 4096 || lens.Height > 4096 || lens.Width*lens.Height > 4096*3072 || (lens.Width|lens.Height)&1 != 0 {
			return fmt.Errorf("unsupported camera %q geometry %dx%d", name, lens.Width, lens.Height)
		}
	}
	root := args[0]
	// An iPad root has its own board's profile (and, after this, our D27 copy of it).
	path := filepath.Join(root, padCameraProfile)
	if _, err := os.Stat(path); os.IsNotExist(err) {
		path = filepath.Join(root, cameraProfile)
	}
	original := path + ".idroid-original"
	source, err := os.ReadFile(original)
	if os.IsNotExist(err) {
		source, err = os.ReadFile(path)
		if err == nil {
			err = writeFileAtomic(original, source)
		}
	}
	if err != nil {
		return err
	}
	profile, err := configureCameraProfile(source, lenses)
	if err != nil {
		return err
	}
	module, err := os.ReadFile(args[1])
	if err != nil {
		return err
	}
	if len(module) == 0 {
		return fmt.Errorf("empty camera provider")
	}
	module = patchIos18VideoOutputHandlersMerge(module)
	target := filepath.Join(root, "System/Library/MediaCapture/ISP.mediacapture")
	if err = os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return err
	}
	if err = writeCameraFile(target, module); err != nil {
		return err
	}
	if err = writeCameraFile(path, profile); err != nil {
		return err
	}
	if provided := filepath.Join(root, cameraProfile); provided != path {
		if err = os.MkdirAll(filepath.Dir(provided), 0755); err != nil {
			return err
		}
		if err = writeCameraFile(provided, profile); err != nil {
			return err
		}
	}
	if err = defaultCameraEncoding(root); err != nil {
		return err
	}
	if err = unwrapShutterLiquidMetallib(root); err != nil {
		return err
	}
	// The D27 guest selects robust panorama without a working robust processor.
	// Its high-resolution result then lacks CropRect and Camera crashes on stop.
	// Use the standard assembler for the bridged stream.
	if path == filepath.Join(root, cameraProfile) && lenses["Back Camera"].Width > 0 {
		if err = seedCameraPreference(root, "com.apple.act.plist", "robustPano.enable", false); err != nil {
			return err
		}
	}
	return publishCameraServices(filepath.Join(root, registryDir, registryFile))
}

func configureCameraProfile(source []byte, lenses map[string]cameraLens) ([]byte, error) {
	var profile map[string]any
	if _, err := plist.Unmarshal(source, &profile); err != nil {
		return nil, err
	}
	devices, _ := profile["AVCaptureDevices"].([]any)
	var active []any
	seen := map[string]bool{}
	// The back camera's preset names, which the ultra wide device takes where it has none.
	backPresets := map[string]any{}
	hasFront := false
	for _, entry := range devices {
		device, _ := entry.(map[string]any)
		switch unique, _ := device["uniqueName"].(string); unique {
		case "Back Camera":
			multi, _ := device["MultiStream"].(map[string]any)
			backPresets, _ = multi["AVCaptureSessionPresets"].(map[string]any)
		case "Front Camera":
			hasFront = true
		}
	}
	for _, entry := range devices {
		device, _ := entry.(map[string]any)
		unique, _ := device["uniqueName"].(string)
		name := profileLensName(unique)
		if unique == padFrontCamera && !hasFront {
			// Presented as the phone's front camera: under its own name, with the phone's port
			// type, iPadOS never opened it. Its distortion correction is the Apple ISP's.
			name = "Front Camera"
			device["uniqueName"] = name
			delete(device, "geometricDistortionCorrection")
			delete(device, "GeometricDistortionCorrectionExpandsImageDimensions")
		}
		lens, ok := lenses[name]
		if !ok || seen[name] {
			continue
		}
		seen[name] = true
		multi, _ := device["MultiStream"].(map[string]any)
		presets, _ := multi["AVCaptureSessionPresets"].(map[string]any)
		if len(presets) == 0 && name == ultraWideCamera {
			// D27's ultra wide device has no presets of its own (an S24 Ultra's firmware): it
			// takes the back camera's names, each set to this lens's own format below.
			presets = map[string]any{}
			for p := range backPresets {
				presets[p] = map[string]any{}
			}
		}
		if len(presets) == 0 {
			if name == ultraWideCamera { // optional: only this lens is left out
				fmt.Fprintf(os.Stderr, "camera: %s has no D27 session presets; left out\n", name)
				delete(seen, name)
				continue
			}
			return nil, fmt.Errorf("%s has no D27 session presets", name)
		}
		format := fmt.Sprintf("%dx%d", lens.Width, lens.Height)
		video := format
		formats := map[string]any{"Common": map[string]any{}, format: map[string]any{
			"Width": lens.Width, "Height": lens.Height, "CaptureStreamFormat": format, "MaxFrameRateOverride": 30}}
		if lens.Width >= 1280 && lens.Height >= 720 {
			video = "720p30"
			formats[video] = map[string]any{"Width": 1280, "Height": 720, "CaptureStreamFormat": format, "MaxFrameRateOverride": 30}
		}
		for p := range presets {
			if p == "Common" {
				continue
			}
			f := video
			if strings.Contains(p, "Photo") {
				f = format
			} else {
				// Keep the physical stream across resolution changes, but give
				// each explicit preset its own output geometry (#2658, #3452).
				for _, size := range [][2]int{{640, 480}, {1920, 1080}, {3840, 2160}} {
					w, h := size[0], size[1]
					key := fmt.Sprintf("%dx%d", w, h)
					if strings.HasSuffix(p, key) && lens.Width >= w && lens.Height >= h {
						f = key
						formats[f] = map[string]any{"Width": w, "Height": h, "CaptureStreamFormat": format, "MaxFrameRateOverride": 30}
						break
					}
				}
			}
			presets[p] = map[string]any{"DeviceFormat": f, "MinFrameRate": 15, "MaxFrameRate": 30}
		}
		device["stillImageNoiseReductionAndFusionScheme"] = 0
		device["MultiStream"] = map[string]any{"AVCaptureSessionPresets": presets, "AVCaptureDeviceFormats": formats,
			"FigCaptureStreamFormats": map[string]any{format: map[string]any{"SensorWidth": lens.Width, "SensorHeight": lens.Height, "MaxFrameRate": 30}}}
		if lens.HasAutoFocus != nil {
			device["hasAutoFocus"] = *lens.HasAutoFocus
			if !*lens.HasAutoFocus {
				device["smoothAutoFocusSupported"] = false
			}
		}
		props := map[string]any{}
		for key, value := range map[string]*float64{"PixelSize": lens.PixelSize, "FocalLength": lens.FocalLength, "LensFNumber": lens.LensFNumber} {
			if value != nil {
				props[key] = *value
			}
		}
		device["iDroidLensProperties"] = props
		kind := cameraLensKinds[name]
		device["iDroidStream"] = kind.stream
		device["iDroidPortType"] = kind.port
		active = append(active, device)
	}
	// The ultra wide lens is optional: a profile without its device keeps the other two.
	want := len(lenses)
	if _, wide := lenses[ultraWideCamera]; wide && !seen[ultraWideCamera] {
		fmt.Fprintf(os.Stderr, "camera: the D27 profile has no ultra wide device; %s left out\n", ultraWideCamera)
		want--
	}
	if len(active) == 0 || len(active) != want {
		return nil, fmt.Errorf("no matching D27 profile for the available lenses")
	}
	profile["AVCaptureDevices"] = active
	// Trim the firmware's large initial camera memory pools and turn off Apple-ISP/Neural
	// effects (Portrait blur/lighting, SemanticRendering, SoftISP, SmartCamera) that the
	// Camera2 NV12 passthrough never uses, so cameracaptured fits alongside iOS on 8 GB
	// phones without pinning hundreds of megabytes or prewarming unused compute shaders.
	if common, ok := profile["AVCaptureDeviceCommonSettings"].(map[string]any); ok {
		if _, ok := common["initialMemoryPoolSizeDistributionsMB"].(map[string]any); ok {
			common["initialMemoryPoolSizeDistributionsMB"] = map[string]any{
				"Default": 8, "RealTime": 24, "WriteCombine": 4,
			}
		}
		for _, k := range []string{
			"BackgroundBlurSupported", "BackgroundReplacementSupported",
			"ReactionEffectsSupported", "StudioLightingSupported",
			"smartCameraSupported", "softISPSupported",
			"livePhotoVitalityScoringSupported", "objectDetectionSupported",
			"faceTrackingSupported",
		} {
			if _, ok := common[k]; ok {
				common[k] = false
			}
		}
		for _, k := range []string{"SemanticRenderingVersion", "SWFRVersion", "DCProcessorVersion"} {
			if _, ok := common[k]; ok {
				common[k] = 0
			}
		}
	}
	return plist.Marshal(profile, plist.BinaryFormat)
}

// On iOS 18.7.2, CMCapture's BWMultiStreamCameraSourceNode updates VideoOutputHandlers
// incrementally (PrimaryScaler, StillImage, SecondaryScaler, then Metadata). The bundled
// ISP.mediacapture replaces state->properties[@"VideoOutputHandlers"] wholesale in set(),
// dropping PrimaryScaler and StillImage so start_stream() returns -12780 and pump() emits
// zero frames. Merge incoming NSDictionary entries into the existing VideoOutputHandlers
// dictionary (releasing the temporary mutable copy via _objc_release_x8) without rebuilding
// the macOS guest bundle. Strictly gated on the known binary SHA-256 and original bytes so
// future provider rebuilds pass through untouched.
func patchIos18VideoOutputHandlersMerge(module []byte) []byte {
	const (
		knownSHA256 = "8d08d7e0d189046c219d20adcae939ac146700cae188922e72042327054138ab"
		hookOffset  = 0x50c8
		hookOrig    = 0xaa1403e2 // mov x2, x20
		hookBranch  = 0x14000fce // b 0x9000
		caveOffset  = 0x9000
	)
	sum := sha256.Sum256(module)
	if hex.EncodeToString(sum[:]) != knownSHA256 {
		return module
	}
	cave := []uint32{
		0xd10403ff, 0xa9007bfd, 0xa90163f7, 0xa9026bf9, 0xa90373fb, 0xaa0003f7,
		0xaa0103f8, 0xaa1503e0, 0xf0000001, 0x9116c021, 0x97fffb70, 0x35000040,
		0x1400003f, 0xb40007d6, 0xf0000028, 0xf9412d00, 0x97fffc8e, 0xaa0003f9,
		0xaa1603e0, 0xaa1903e1, 0x97fffc8e, 0x360006c0, 0xaa1403e0, 0xaa1903e1,
		0x97fffc8a, 0x36000640, 0xaa1603e0, 0xf0000028, 0xf940d101, 0x97fffc79,
		0xaa0003f9, 0xb4000580, 0xf90023ff, 0xf90027ff, 0xf9002bff, 0xf9002fff,
		0xf90033ff, 0xf90037ff, 0xf9003bff, 0xf9003fff, 0xaa1403e0, 0xf0000028,
		0xf940b901, 0x910103e2, 0x910203e3, 0x52800204, 0x97fffc68, 0xaa0003fa,
		0xb400027a, 0xd280001b, 0xf94027e8, 0xf87b791c, 0xaa1403e0, 0xf0000028,
		0xf940b501, 0xaa1c03e2, 0x97fffc5e, 0xaa0003e2, 0xb40000a2, 0xaa1903e0,
		0xaa1803e1, 0xaa1c03e3, 0x97fffc58, 0x9100077b, 0xeb1a037f, 0x54fffe23,
		0x17ffffe6, 0xaa1703e0, 0xaa1803e1, 0xaa1903e2, 0xaa1503e3, 0x97fffc4f,
		0xaa1903e8, 0x97fffc6d, 0x14000006, 0xaa1703e0, 0xaa1803e1, 0xaa1403e2,
		0xaa1503e3, 0x97fffc47, 0xa94373fb, 0xa9426bf9, 0xa94163f7, 0xa9407bfd,
		0x910403ff, 0x17ffefe5,
	}
	caveBytes := len(cave) * 4
	if caveOffset+caveBytes > len(module) || binary.LittleEndian.Uint32(module[hookOffset:hookOffset+4]) != hookOrig {
		return module
	}
	for _, b := range module[caveOffset : caveOffset+caveBytes] {
		if b != 0 {
			return module
		}
	}
	out := make([]byte, len(module))
	copy(out, module)
	binary.LittleEndian.PutUint32(out[hookOffset:hookOffset+4], hookBranch)
	for i, w := range cave {
		binary.LittleEndian.PutUint32(out[caveOffset+i*4:caveOffset+(i+1)*4], w)
	}
	return out
}

func writeCameraFile(path string, data []byte) error {
	old, err := os.ReadFile(path)
	if err == nil && bytes.Equal(old, data) {
		return nil
	}
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return writeFileAtomic(path, data)
}

// On iOS 18, CameraUI's ShutterLiquid.metallib is a Mach-O precompiled AIR archive wrapping a
// standard MTLB library in (__TEXT, __metallib). Passing the Mach-O wrapper directly makes
// newBinaryArchiveWithDescriptor:error: fail and CameraUI crashes inserting nil into an NSArray.
// Extract the inner MTLB idempotently (preserving .idroid-original) so Metal compiles it normally.
func unwrapShutterLiquidMetallib(root string) error {
	path := filepath.Join(root, "System/Library/PrivateFrameworks/CameraUI.framework/ShutterLiquid.metallib")
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	mtlb, ok := extractEmbeddedMetallib(raw)
	if !ok {
		return nil
	}
	orig := path + ".idroid-original"
	if _, err := os.Stat(orig); os.IsNotExist(err) {
		if err := writeFileAtomic(orig, raw); err != nil {
			return err
		}
	}
	return writeCameraFile(path, mtlb)
}

func extractEmbeddedMetallib(raw []byte) ([]byte, bool) {
	if len(raw) < 32 || binary.LittleEndian.Uint32(raw[0:4]) != 0xFEEDFACF {
		return nil, false
	}
	ncmds := binary.LittleEndian.Uint32(raw[16:20])
	sizeofcmds := binary.LittleEndian.Uint32(raw[20:24])
	if uint64(32)+uint64(sizeofcmds) > uint64(len(raw)) {
		return nil, false
	}
	off := uint64(32)
	end := uint64(32) + uint64(sizeofcmds)
	for i := uint32(0); i < ncmds; i++ {
		if off+8 > end {
			return nil, false
		}
		cmd := binary.LittleEndian.Uint32(raw[off : off+4])
		cmdsize := uint64(binary.LittleEndian.Uint32(raw[off+4 : off+8]))
		if cmdsize < 8 || off+cmdsize > end {
			return nil, false
		}
		if cmd == 0x19 && cmdsize >= 72 { // LC_SEGMENT_64
			segname := string(bytes.TrimRight(raw[off+8:off+24], "\x00"))
			nsects := uint64(binary.LittleEndian.Uint32(raw[off+64 : off+68]))
			if segname == "__TEXT" && 72+nsects*80 <= cmdsize {
				for s := uint64(0); s < nsects; s++ {
					sp := off + 72 + s*80
					sectname := string(bytes.TrimRight(raw[sp:sp+16], "\x00"))
					if sectname != "__metallib" {
						continue
					}
					secSize := binary.LittleEndian.Uint64(raw[sp+40 : sp+48])
					secOff := uint64(binary.LittleEndian.Uint32(raw[sp+48 : sp+52]))
					if secSize < 24 || secOff+secSize > uint64(len(raw)) {
						return nil, false
					}
					sec := raw[secOff : secOff+secSize]
					if string(sec[:4]) != "MTLB" {
						return nil, false
					}
					total := binary.LittleEndian.Uint64(sec[16:24])
					if total >= 24 && total <= uint64(len(sec)) {
						return sec[:total], true
					}
					return sec, true
				}
			}
		}
		off += cmdsize
	}
	return nil, false
}

// The D27 software capture path can encode JPEG. Only seed the default when
// the guest user has not already selected a capture format.
func defaultCameraEncoding(root string) error {
	return seedCameraPreference(root, "com.apple.camera.plist", "CAMUserPreferenceCaptureEncodingBehavior", 1)
}

func seedCameraPreference(root, file, key string, value any) error {
	path := filepath.Join(root, "private/var/mobile/Library/Preferences", file)
	prefs := map[string]any{}
	raw, err := os.ReadFile(path)
	if err == nil {
		if _, err = plist.Unmarshal(raw, &prefs); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if _, ok := prefs[key]; ok {
		return nil
	}
	prefs[key] = value
	if key == "CAMUserPreferenceCaptureEncodingBehavior" {
		// CameraUI otherwise migrates Most Compatible back to High Efficiency
		// on first launch, requesting a file type the software encoder lacks.
		prefs["CAMUserPreferenceDidPerformSpatialOverCaptureHighEfficiencyUpgrade"] = true
	}
	out, err := plist.Marshal(prefs, plist.BinaryFormat)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return writeFileAtomic(path, out)
}

func publishCameraServices(path string) error {
	tree, err := readRegistry(path)
	if err != nil {
		return err
	}
	_, children, _ := registryNodes(tree)
	for _, child := range children {
		platform, services, _ := registryNodes(child)
		class, _ := platform.get("class")
		if class != vStr("AppleARMPE") {
			continue
		}
		ids := &ids{maxRegistryID(tree) + 1}
		for _, s := range cameraServices(ids) {
			idx := -1
			for i, entry := range services {
				node, _, _ := registryNodes(entry)
				cls, _ := node.get("class")
				if cls == vStr(s.class) {
					id, _ := node.get("id")
					v, ok := id.(vNum)
					if !ok {
						return fmt.Errorf("invalid %s service ID", s.class)
					}
					s.id = uint64(v)
					idx = i
					break
				}
			}
			if idx < 0 {
				services = append(services, nodeValue(s))
			} else {
				services[idx] = nodeValue(s)
			}
		}
		platform.set("children", services)
		return writeCameraFile(path, serializeRegistry(tree))
	}
	return fmt.Errorf("camera registry has no AppleARMPE")
}
