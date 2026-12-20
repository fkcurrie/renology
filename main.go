package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"renology/camera"
	"renology/cloudauth"
	"renology/models"
	"renology/renogy"
	"renology/storage"
	"renology/web"
)

func main() {
	targetMAC := flag.String("mac", "60:98:66:F9:84:D6", "Target Renogy BT MAC address")
	pollSec := flag.Int("interval", 5, "Polling interval in seconds")
	outputDir := flag.String("out", "./data", "Directory to store telemetry logs (JSONL, CSV, latest)")
	deviceID := flag.Int("device-id", 255, "Modbus Device ID (default 255/0xFF for Renogy BT)")
	httpAddr := flag.String("http", ":8080", "HTTP kiosk dashboard listen address (e.g. :8080, or \"\" to disable)")
	kiosk := flag.Bool("kiosk", false, "Launch browser automatically in full-screen kiosk mode")
	webOnly := flag.Bool("web-only", false, "Run only the kiosk web server without polling BLE")
	simulate := flag.Bool("simulate", false, "Run in simulation mode for testing / offline verification")
	showStatus := flag.Bool("status", false, "Print summary of RF survey and latest telemetry status")
	recentMin := flag.Int("recent", 0, "Print telemetry summary and time-series table for the last N minutes (e.g. -recent 60)")
	rawOutput := flag.Bool("raw", false, "When using -recent, print individual raw samples instead of minute aggregates")
	cloudURL := flag.String("cloud-url", "", "Remote Cloud Run URL to push live telemetry to (e.g. https://solar.sfle.ca)")
	cloudToken := flag.String("cloud-token", "", "Token for authenticating cloud push requests")
	cloudIntervalSec := flag.Int("cloud-interval", 30, "Cloud Run telemetry push interval in seconds (or RENOLOGY_CLOUD_INTERVAL_SEC)")
	saKeyFile := flag.String("sa-key", "", "Path to GCP Service Account JSON key for IAP JWT pushes (or RENOLOGY_SA_KEY_FILE)")
	cloudRelay := flag.Bool("cloud-relay", false, "Run in Cloud Run relay mode (ingests telemetry pushes, serves kiosk)")
	batteryAh := flag.Int("battery-ah", models.DefaultBatteryCapacityAh, "Nominal 12.8V LiFePO4 battery bank capacity in Ah (or RENOLOGY_BATTERY_AH)")
	inspectRoverProfile := flag.Bool("inspect-rover-profile", false, "One-shot BLE read of Rover 0xE002–0xE014 configuration registers and exit")
	applyRoverProfile := flag.String("apply-rover-profile", "", "Guarded one-shot Rover EEPROM profile preset (e.g. lfp-170-conservative); defaults to -dry-run=true")
	dryRun := flag.Bool("dry-run", true, "When used with -apply-rover-profile, preview planned register writes without modifying Rover EEPROM")
	dryRunFromLatest := flag.Bool("from-latest", false, "When used with -apply-rover-profile -dry-run, plan against latest_status.json without opening a BLE connection")
	verbose := flag.Bool("verbose", false, "Enable verbose packet-level debug output")
	flag.Parse()

	if envAh := os.Getenv("RENOLOGY_BATTERY_AH"); envAh != "" {
		if v, err := strconv.Atoi(strings.TrimSpace(envAh)); err == nil && v > 0 {
			*batteryAh = v
		}
	}
	models.SetDefaultBankCapacityAh(*batteryAh)

	if envCloudInt := os.Getenv("RENOLOGY_CLOUD_INTERVAL_SEC"); envCloudInt != "" {
		if v, err := strconv.Atoi(strings.TrimSpace(envCloudInt)); err == nil && v >= 5 {
			*cloudIntervalSec = v
		}
	}
	if *cloudIntervalSec < 5 {
		*cloudIntervalSec = 5
	}

	// Support Google Cloud Run PORT environment variable
	if envPort := os.Getenv("PORT"); envPort != "" {
		*httpAddr = ":" + envPort
	}
	if envToken := os.Getenv("RENOLOGY_CLOUD_TOKEN"); envToken != "" && *cloudToken == "" {
		*cloudToken = envToken
	}
	if envCloudURL := os.Getenv("RENOLOGY_CLOUD_URL"); envCloudURL != "" && *cloudURL == "" {
		*cloudURL = envCloudURL
	}
	if envSAKey := os.Getenv("RENOLOGY_SA_KEY_FILE"); envSAKey != "" && *saKeyFile == "" {
		*saKeyFile = envSAKey
	}
	if *cloudRelay {
		*webOnly = true
	}

	absOutDir, err := filepath.Abs(*outputDir)
	if err != nil {
		log.Fatalf("Invalid output directory: %v", err)
	}

	if *showStatus {
		printStatusReport(absOutDir)
		return
	}

	if *recentMin > 0 {
		printRecentReport(absOutDir, *recentMin, *rawOutput)
		return
	}

	if *inspectRoverProfile {
		if err := runInspectRoverProfile(*targetMAC, byte(*deviceID), *verbose); err != nil {
			log.Fatalf("Rover profile inspection failed: %v", err)
		}
		return
	}

	if strings.TrimSpace(*applyRoverProfile) != "" {
		if err := runApplyRoverProfile(*targetMAC, byte(*deviceID), *applyRoverProfile, *dryRun, *dryRunFromLatest, absOutDir, *verbose); err != nil {
			log.Fatalf("Rover profile apply failed: %v", err)
		}
		return
	}

	store, err := storage.NewStorage(absOutDir)
	if err != nil {
		log.Fatalf("Failed to initialize storage: %v", err)
	}
	defer store.Close()

	fmt.Println("=====================================================")
	fmt.Println("  Renogy Solar Telemetry Poller (Go Native)")
	fmt.Println("=====================================================")
	fmt.Printf(" Target MAC:       %s\n", *targetMAC)
	fmt.Printf(" Poll Interval:    %d seconds\n", *pollSec)
	fmt.Printf(" Modbus Device ID: 0x%02X (%d)\n", *deviceID, *deviceID)
	fmt.Printf(" Simulation Mode:  %v\n", *simulate)
	fmt.Printf(" Storage Dir:      %s\n", absOutDir)
	if *httpAddr != "" {
		fmt.Printf(" Kiosk Dashboard:  http://localhost%s\n", *httpAddr)
		fmt.Printf(" Kiosk Fullscreen: %v\n", *kiosk)
	}
	fmt.Printf(" Web Only Mode:    %v\n", *webOnly)
	fmt.Println(" Output Files & Database:")
	fmt.Printf("   - %s (scalable SQLite database)\n", filepath.Join(absOutDir, "renology.db"))
	fmt.Printf("   - %s (live snapshot)\n", filepath.Join(absOutDir, "latest_status.json"))
	fmt.Printf("   - %s (append-only history)\n", filepath.Join(absOutDir, "renology_telemetry.jsonl"))
	fmt.Printf("   - %s (CSV export)\n", filepath.Join(absOutDir, "renology_history.csv"))
	fmt.Println("=====================================================")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigChan
		fmt.Println("\nReceived termination signal. Shutting down gracefully...")
		cancel()
	}()

	var wg sync.WaitGroup

	// Build shared Google Cloud IAP self-signed JWT transport if a service account key is configured.
	var cloudTransport http.RoundTripper
	if *cloudURL != "" && *saKeyFile != "" {
		tr, err := cloudauth.NewIAPTransportFromKeyFile(*cloudURL, *saKeyFile, nil)
		if err != nil {
			log.Printf("[Cloud Auth] Warning: IAP JWT init failed (%v); falling back to plain HTTP transport", err)
		} else {
			cloudTransport = tr
			log.Printf("[Cloud Auth] Enabled Google Cloud IAP self-signed JWT authentication for %s", *cloudURL)
		}
	}

	// 1. Start embedded Kiosk Web Server if configured
	if *httpAddr != "" {
		firestoreProject := os.Getenv("RENOLOGY_FIRESTORE_PROJECT")
		if firestoreProject == "" {
			firestoreProject = os.Getenv("GOOGLE_CLOUD_PROJECT")
		}
		dashboardURL := os.Getenv("RENOLOGY_DASHBOARD_URL")
		if dashboardURL == "" {
			dashboardURL = "https://solar.sfle.ca"
		}
		webServer, err := web.NewServer(web.ServerConfig{
			ListenAddr:        *httpAddr,
			Storage:           store,
			Verbose:           *verbose,
			CloudRelay:        *cloudRelay,
			CloudURL:          *cloudURL,
			CloudToken:        *cloudToken,
			CloudTransport:    cloudTransport,
			FirestoreProject:  firestoreProject,
			FirestoreDatabase: os.Getenv("RENOLOGY_FIRESTORE_DB"),
			DashboardURL:      dashboardURL,
			VAPIDSubject:      os.Getenv("RENOLOGY_VAPID_SUBJECT"),
		})
		if err != nil {
			log.Fatalf("Failed to initialize web server: %v", err)
		}

		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := webServer.Start(ctx); err != nil {
				log.Printf("[Web] Web server stopped: %v", err)
			}
		}()

		if *kiosk {
			go launchKioskBrowser("http://localhost" + *httpAddr)
		}
	}

	// Pre-warm history cache AFTER the web server has initialised and started binding,
	// so /api/status is reachable immediately on boot while SQLite aggregates load in background.
	if store != nil {
		go func() {
			if _, err := store.GetHistory(time.Now()); err == nil {
				log.Println("[Storage] Historical telemetry cache pre-warmed successfully.")
			}
		}()
	}

	// 2. Start Edge Camera Worker if not running in cloud relay mode
	var cameraWorker *camera.EdgeWorker
	if !*cloudRelay {
		targetURL := *cloudURL
		if targetURL == "" && *httpAddr != "" {
			targetURL = "http://localhost" + *httpAddr
		}
		if targetURL != "" {
			cameraWorker = camera.NewEdgeWorker(targetURL, *cloudToken, nil)
			cameraWorker.SetTransport(cloudTransport)
			if *cloudURL != "" {
				// Cloud Run mode: wake camera via camera_action returned by POST /api/telemetry/push
				// rather than polling /api/camera/wait-request (keeps Cloud Run within free tier).
				cameraWorker.SetPushTriggered(true)
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				time.Sleep(1 * time.Second)
				cameraWorker.Start(ctx)
			}()
		}
	}

	// 2b. Start Cloud Pusher if configured
	if *cloudURL != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pushInterval := time.Duration(*cloudIntervalSec) * time.Second
			startCloudPusher(ctx, *cloudURL, *cloudToken, cloudTransport, store, pushInterval, *verbose, cameraWorker)
		}()
	}

	// 3. Run Poller or Web-Only Mode
	if *webOnly {
		log.Println("[Renology] Running in web-only kiosk mode (BLE polling disabled). Press Ctrl+C to stop.")
		<-ctx.Done()
	} else if *simulate {
		runSimulator(ctx, time.Duration(*pollSec)*time.Second, store, *targetMAC)
	} else {
		client := renogy.NewClient(renogy.ClientConfig{
			TargetMAC:    *targetMAC,
			DeviceID:     byte(*deviceID),
			PollInterval: time.Duration(*pollSec) * time.Second,
			Storage:      store,
			Verbose:      *verbose,
		})

		if err := client.Start(ctx); err != nil {
			log.Fatalf("Client error: %v", err)
		}
	}

	// Wait for background workers and web server to cleanly finish before closing storage
	wg.Wait()
	fmt.Println("Renology poller stopped.")
}

func launchKioskBrowser(url string) {
	time.Sleep(800 * time.Millisecond) // Allow web server to bind socket

	candidates := [][]string{
		{"chromium", "--kiosk", "--noerrdialogs", "--disable-infobars", url},
		{"chromium-browser", "--kiosk", "--noerrdialogs", "--disable-infobars", url},
		{"google-chrome", "--kiosk", "--noerrdialogs", "--disable-infobars", url},
		{"firefox", "--kiosk", url},
		{"xdg-open", url},
	}

	for _, cmdArgs := range candidates {
		bin, err := exec.LookPath(cmdArgs[0])
		if err == nil {
			log.Printf("[Kiosk] Launching kiosk display using %s (%s)", bin, url)
			cmd := exec.Command(bin, cmdArgs[1:]...)
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			if err := cmd.Start(); err != nil {
				log.Printf("[Kiosk] Warning: failed to start %s: %v", bin, err)
				continue
			}
			return
		}
	}
	log.Printf("[Kiosk] Note: No browser found to auto-launch kiosk. Open %s manually.", url)
}

func runSimulator(ctx context.Context, interval time.Duration, store *storage.Storage, mac string) {
	log.Printf("[Simulator] Running simulated Rover 40A telemetry poller every %v...", interval)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var counter int
	whToday := 480

	for {
		counter++
		whToday += 1
		now := time.Now()
		vBatt := 13.6 + float64(counter%5)*0.02
		aBatt := 15.4 + float64(counter%3)*0.1
		pBatt := float64(int(vBatt*aBatt*10+0.5)) / 10.0

		telem := &models.Telemetry{
			Timestamp:               now,
			MACAddress:              mac,
			DeviceName:              "BT-TH-66F984D6",
			Model:                   "RNG-CTRL-RVR40",
			DeviceID:                0xFF,
			DeviceType:              "Solar Charge Controller",
			RSSI:                    -72,
			RatedVoltageVolts:       12,
			RatedCurrentAmps:        40,
			BatterySOC:              98,
			BatteryVoltage:          vBatt,
			BatteryCurrent:          aBatt,
			BatteryPower:            pBatt,
			ControllerTemperatureC:  28,
			BatteryTemperatureC:     22,
			ChargingStatus:          "MPPT",
			BatteryType:             "Lithium (LFP)",
			PVVoltage:               36.2,
			PVCurrent:               5.80,
			PVPower:                 210,
			LoadStatus:              "Off",
			PowerGenerationTodayWh:  whToday,
			PowerGenerationTotalKWh: 142.5,
		}

		if err := store.Save(telem); err != nil {
			log.Printf("[Simulator] Storage error: %v", err)
		}

		fmt.Printf("[%s] %s | Battery: %d%% %.2fV %.2fA (%.1fW) | Solar PV: %.1fV %.2fA (%dW) | State: %s | Today: %d Wh\n",
			telem.Timestamp.Format("15:04:05"),
			telem.Model,
			telem.BatterySOC,
			telem.BatteryVoltage,
			telem.BatteryCurrent,
			telem.BatteryPower,
			telem.PVVoltage,
			telem.PVCurrent,
			telem.PVPower,
			telem.ChargingStatus,
			telem.PowerGenerationTodayWh,
		)

		select {
		case <-ticker.C:
		case <-ctx.Done():
			return
		}
	}
}

func printStatusReport(dataDir string) {
	fmt.Println("=====================================================")
	fmt.Println("  Renology RF Survey & Connection Status Report")
	fmt.Println("=====================================================")

	rfFile := filepath.Join(dataDir, "rf_survey.csv")
	f, err := os.Open(rfFile)
	if err != nil {
		fmt.Printf("No RF survey data found yet at %s\n", rfFile)
		return
	}
	defer f.Close()

	r := csv.NewReader(f)
	// Read header
	_, err = r.Read()
	if err != nil {
		fmt.Println("Empty RF survey file.")
		return
	}

	var count int
	var minRSSI = 0
	var maxRSSI = -999
	var sumRSSI int
	var successCount int
	var latestTime string
	var latestMAC string
	var latestRSSI int
	var latestErr string

	for {
		record, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil || len(record) < 6 {
			continue
		}

		count++
		latestTime = record[0]
		latestMAC = record[1]
		rssi, _ := strconv.Atoi(record[3])
		conn := record[4] == "true"
		latestErr = record[5]
		latestRSSI = rssi

		if count == 1 {
			minRSSI = rssi
			maxRSSI = rssi
		} else {
			if rssi < minRSSI {
				minRSSI = rssi
			}
			if rssi > maxRSSI {
				maxRSSI = rssi
			}
		}
		sumRSSI += rssi

		if conn {
			successCount++
		}
	}

	if count == 0 {
		fmt.Println("No RF measurements recorded yet.")
		return
	}

	avgRSSI := float64(sumRSSI) / float64(count)

	fmt.Printf(" Target Device:        %s\n", latestMAC)
	fmt.Printf(" Latest Sample Time:   %s\n", latestTime)
	fmt.Printf(" Total Survey Samples: %d\n", count)
	fmt.Printf(" Latest RSSI:          %d dBm\n", latestRSSI)
	fmt.Printf(" Min / Max / Avg RSSI: %d / %d / %.1f dBm\n", minRSSI, maxRSSI, avgRSSI)
	fmt.Printf(" Connection Successes: %d / %d\n", successCount, count)
	if successCount == 0 {
		fmt.Printf(" Last Link Error:      %s\n", latestErr)
		fmt.Println(" Status Summary:       Fringe RF attenuation (< -94 dBm threshold).")
		fmt.Println(" Action Needed:        Move laptop closer to solar controller (Target: -60 to -85 dBm).")
	} else {
		fmt.Println(" Status Summary:       CONNECTED! Live telemetry is streaming.")
	}

	// Check latest telemetry
	latestPath := filepath.Join(dataDir, "latest_status.json")
	if data, err := os.ReadFile(latestPath); err == nil && len(data) > 0 {
		fmt.Println("-----------------------------------------------------")
		fmt.Printf(" Latest Telemetry Snapshot (%s):\n", latestPath)
		fmt.Println(string(data))
	}
	fmt.Println("=====================================================")
}

// printRecentReport outputs an executive summary and time-series table for the last N minutes.
func printRecentReport(dataDir string, minutes int, raw bool) {
	store, err := storage.NewStorage(dataDir)
	if err != nil {
		log.Fatalf("Failed to open storage: %v", err)
	}
	defer store.Close()

	summary, rawRecords, err := store.GetRecentTelemetry(minutes, time.Now())
	if err != nil {
		log.Fatalf("Failed to query recent telemetry: %v", err)
	}

	fmt.Println("========================================================================================================")
	fmt.Printf("  RENOLOGY SOLAR TELEMETRY REPORT — LAST %d MINUTES\n", minutes)
	fmt.Printf("  Window:            %s to %s\n", summary.StartTime.Local().Format("15:04:05"), summary.EndTime.Local().Format("15:04:05"))
	fmt.Println("========================================================================================================")
	fmt.Printf("  Samples Recorded:  %d samples (~1 sample every 5s)\n", summary.TotalSamples)
	fmt.Printf("  Battery Tank:      %d%% Full (Avg %.2fV) • Lithium LFP\n", summary.BatterySOC, summary.AvgBatteryV)
	fmt.Printf("  Solar Sun Voltage: Avg %.1fV (Min %.1fV, Max %.1fV)\n", summary.AvgPVVoltage, summary.MinPVVoltage, summary.MaxPVVoltage)
	fmt.Printf("  Solar Power:       Avg %.1fW (Peak %dW)\n", summary.AvgSolarWatts, summary.PeakSolarWatts)
	fmt.Printf("  Today's Yield:     %d Wh (cumulative)\n", summary.TodayYieldWh)
	fmt.Printf("  Status Narrative:  %s\n", summary.StatusSummary)
	fmt.Println("--------------------------------------------------------------------------------------------------------")

	if len(summary.MinutePoints) == 0 && len(rawRecords) == 0 {
		fmt.Println("  No telemetry data found for this time window.")
		fmt.Println("========================================================================================================")
		return
	}

	if raw {
		fmt.Printf(" %-8s | %-10s | %-10s | %-8s | %-10s | %-10s | %-8s | %s\n",
			"TIME", "PV VOLTS", "PV POWER", "BATT SOC", "BATT VOLTS", "BATT AMPS", "TODAY WH", "STATUS")
		fmt.Println("--------------------------------------------------------------------------------------------------------")
		for _, r := range rawRecords {
			fmt.Printf(" %-8s | %8.1fV | %8dW | %7d%% | %8.2fV | %+8.2fA | %6dWh | %s\n",
				r.Timestamp.Local().Format("15:04:05"),
				r.PVVoltage,
				r.PVPower,
				r.BatterySOC,
				r.BatteryVoltage,
				r.BatteryCurrent,
				r.PowerGenerationTodayWh,
				r.ChargingStatus,
			)
		}
	} else {
		fmt.Printf(" %-6s | %-10s | %-14s | %-8s | %-10s | %-10s | %-8s | %s\n",
			"TIME", "SUN VOLTS", "SOLAR POWER", "BATT SOC", "BATT VOLTS", "NET AMPS", "TODAY WH", "SYSTEM MODE / STORY")
		fmt.Println("--------------------------------------------------------------------------------------------------------")
		for _, p := range summary.MinutePoints {
			powerStr := fmt.Sprintf("%dW (Pk %dW)", p.SolarPowerW, p.PeakSolarW)
			fmt.Printf(" %-6s | %8.1fV | %-14s | %7d%% | %8.2fV | %+8.2fA | %6dWh | %s\n",
				p.TimeLabel,
				p.PVVoltage,
				powerStr,
				p.BatterySOC,
				p.BatteryVoltage,
				p.BatteryCurrent,
				p.TodayYieldWh,
				p.Mode,
			)
		}
	}
	fmt.Println("========================================================================================================")
}

// startCloudPusher runs a resilient background worker that pushes live telemetry,
// weather readings, and historical curves to Cloud Run, and triggers the edge
// camera worker whenever Cloud Run reports an active viewer in the push response.
func startCloudPusher(ctx context.Context, cloudURL, token string, transport http.RoundTripper, store *storage.Storage, interval time.Duration, verbose bool, cameraWorker *camera.EdgeWorker) {
	cloudURL = strings.TrimRight(cloudURL, "/")
	pushURL := cloudURL + "/api/telemetry/push"
	httpClient := &http.Client{
		Timeout:   8 * time.Second,
		Transport: transport,
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	log.Printf("[Cloud Pusher] Starting telemetry sync to %s (interval %v)", pushURL, interval)

	historyCounter := 0

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			latest, err := store.GetLatest()
			if err != nil || latest == nil {
				continue
			}

			// Gather local weather station snapshot if available
			var weatherData map[string]interface{}
			if wResp, err := httpClient.Get("http://127.0.0.1:8088/api/weather/current"); err == nil {
				_ = json.NewDecoder(wResp.Body).Decode(&weatherData)
				wResp.Body.Close()
			}

			// Include multi-timespan history on first push and every 3rd push (~90s at 30s cadence)
			var hist *models.HistoryResponse
			if historyCounter%3 == 0 {
				if h, err := store.GetHistory(time.Now()); err == nil {
					hist = h
				}
			}
			historyCounter++

			payload := models.CloudSyncPayload{
				Telemetry: latest,
				Weather:   weatherData,
				History:   hist,
				Timestamp: time.Now(),
			}

			bodyBytes, err := json.Marshal(payload)
			if err != nil {
				continue
			}

			sendBytes := bodyBytes
			isGzip := false
			if len(bodyBytes) > 4096 {
				var gzBuf bytes.Buffer
				gzw := gzip.NewWriter(&gzBuf)
				if _, wErr := gzw.Write(bodyBytes); wErr == nil && gzw.Close() == nil {
					sendBytes = gzBuf.Bytes()
					isGzip = true
				}
			}

			req, err := http.NewRequestWithContext(ctx, http.MethodPost, pushURL, bytes.NewReader(sendBytes))
			if err != nil {
				continue
			}
			req.Header.Set("Content-Type", "application/json")
			if isGzip {
				req.Header.Set("Content-Encoding", "gzip")
			}
			if token != "" {
				req.Header.Set("X-Renology-Token", token)
			}

			resp, err := httpClient.Do(req)
			if err != nil {
				if verbose {
					log.Printf("[Cloud Pusher] Sync error: %v", err)
				}
				continue
			}
			if resp.StatusCode != http.StatusOK {
				resp.Body.Close()
				log.Printf("[Cloud Pusher] Remote returned status %d (raw=%dB wire=%dB history=%v)", resp.StatusCode, len(bodyBytes), len(sendBytes), hist != nil)
				continue
			}
			var pushResp struct {
				Status       string `json:"status"`
				CameraAction string `json:"camera_action"`
			}
			if err := json.NewDecoder(io.LimitReader(resp.Body, 16*1024)).Decode(&pushResp); err == nil {
				if pushResp.CameraAction == "start" && cameraWorker != nil {
					cameraWorker.Trigger()
				}
			}
			resp.Body.Close()
		}
	}
}

func formatTempComp(tc *int) string {
	if tc == nil {
		return "UNREAD"
	}
	if *tc == 0 {
		return "0 mV/°C/2V (OFF)"
	}
	return fmt.Sprintf("-%d mV/°C/2V", *tc)
}

func printRoverProfileSummary(label string, p *models.ControllerChargeProfile) {
	if p == nil {
		fmt.Printf("%s: <nil>\n", label)
		return
	}
	fmt.Printf("── %s ─────────────────────────────────────────\n", label)
	fmt.Printf("  0xE002 Nominal Capacity:     %d Ah\n", p.NominalCapacityAh)
	fmt.Printf("  0xE003 System Voltage:       %s (recognised %dV)\n", p.SystemVoltageSetting, p.RecognizedVoltageV)
	fmt.Printf("  0xE004 Battery Type:         %d (%s)\n", p.BatteryTypeCode, p.BatteryType)
	fmt.Printf("  0xE005 Over-Voltage Disch:   %.1f V\n", p.OverVoltageV)
	fmt.Printf("  0xE006 Charging Limit:       %.1f V\n", p.ChargingLimitV)
	fmt.Printf("  0xE007 Equalisation Voltage: %.1f V\n", p.EqualizeV)
	fmt.Printf("  0xE008 Boost Voltage:        %.1f V\n", p.BoostV)
	fmt.Printf("  0xE009 Float Voltage:        %.1f V\n", p.FloatV)
	fmt.Printf("  0xE00A Boost Return:         %.1f V\n", p.BoostReturnV)
	fmt.Printf("  0xE00B Over-Disch Return:    %.1f V\n", p.OverDischargeReturnV)
	fmt.Printf("  0xE00C Under-Voltage Warn:   %.1f V\n", p.UnderVoltageWarnV)
	fmt.Printf("  0xE00D Over-Discharge:       %.1f V\n", p.OverDischargeV)
	fmt.Printf("  0xE00E Over-Disch Limit:     %.1f V\n", p.OverDischargeLimitV)
	fmt.Printf("  0xE011 Equalise Duration:    %d min\n", p.EqualizeDurationMin)
	fmt.Printf("  0xE012 Boost Duration:       %d min\n", p.BoostDurationMin)
	fmt.Printf("  0xE013 Equalise Interval:    %d days\n", p.EqualizeIntervalDays)
	fmt.Printf("  0xE014 Temp Compensation:    %s\n", formatTempComp(p.TempCompCoeff))
	fmt.Printf("  Extended Block (0xE002-14):  %v\n", p.ExtendedProfileRead)
	fmt.Printf("  LFP Profile Health:          %s\n", strings.ToUpper(p.HealthStatus))
	for _, w := range p.HealthWarnings {
		fmt.Printf("    ! %s\n", w)
	}
}

func runInspectRoverProfile(mac string, deviceID byte, verbose bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	client := renogy.NewClient(renogy.ClientConfig{
		TargetMAC: mac,
		DeviceID:  deviceID,
		Verbose:   verbose,
	})
	devName, addr, rssi, err := client.ConnectOnce(ctx)
	if err != nil {
		return err
	}
	defer client.Disconnect()
	fmt.Printf("Connected to %s [%s] (RSSI %d dBm)\n", devName, addr, rssi)

	prof, err := client.ReadExtendedProfile(ctx)
	if err != nil {
		return err
	}
	printRoverProfileSummary("Live Rover 0xE002–0xE014 Profile", prof)
	raw, _ := json.MarshalIndent(prof, "", "  ")
	fmt.Printf("\nJSON:\n%s\n", string(raw))
	return nil
}

type staticProfileTransport struct {
	prof *models.ControllerChargeProfile
}

func (s *staticProfileTransport) ReadExtendedProfile(_ context.Context) (*models.ControllerChargeProfile, error) {
	cp := *s.prof
	return &cp, nil
}

func (s *staticProfileTransport) WriteSingleRegister(_ context.Context, _, _ uint16) error {
	return fmt.Errorf("writes disabled in -from-latest dry-run mode")
}

func (s *staticProfileTransport) WriteMultipleRegisters(_ context.Context, _ uint16, _ []uint16) error {
	return fmt.Errorf("writes disabled in -from-latest dry-run mode")
}

func runApplyRoverProfile(mac string, deviceID byte, presetName string, dryRun bool, fromLatest bool, outDir string, verbose bool) error {
	target, err := renogy.ProfilePresetByName(presetName)
	if err != nil {
		return err
	}
	if fromLatest && !dryRun {
		return fmt.Errorf("-from-latest is only valid with -dry-run=true")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	var transport renogy.RoverModbusTransport
	if fromLatest {
		raw, err := os.ReadFile(filepath.Join(outDir, "latest_status.json"))
		if err != nil {
			return fmt.Errorf("read latest_status.json: %w", err)
		}
		var telem models.Telemetry
		if err := json.Unmarshal(raw, &telem); err != nil {
			return fmt.Errorf("parse latest_status.json: %w", err)
		}
		if telem.ControllerProfile == nil {
			return fmt.Errorf("latest_status.json has no controller_profile yet")
		}
		transport = &staticProfileTransport{prof: telem.ControllerProfile}
	} else {
		client := renogy.NewClient(renogy.ClientConfig{
			TargetMAC: mac,
			DeviceID:  deviceID,
			Verbose:   verbose,
		})
		devName, addr, rssi, err := client.ConnectOnce(ctx)
		if err != nil {
			return err
		}
		defer client.Disconnect()
		fmt.Printf("Connected to %s [%s] (RSSI %d dBm)\n", devName, addr, rssi)
		transport = client
	}

	res, err := renogy.ApplyRoverProfile(ctx, transport, target, dryRun, 350*time.Millisecond)
	if res != nil {
		printRoverProfileSummary("Before (Current Rover Registers)", res.Before)
		fmt.Printf("\nTarget Preset: %s\n  %s\n", target.Name, target.Description)
		fmt.Printf("\nPlanned Writes (%d registers, monotonic-safe order):\n", len(res.PlannedWrites))
		for i, w := range res.PlannedWrites {
			fmt.Printf("  %2d. %s %-25s : %s -> %s (raw=%d)\n", i+1, w.RegisterHex, w.Name, w.Before, w.After, w.RawValue)
		}
		if dryRun {
			fmt.Println("\n[DRY RUN] Zero Modbus writes sent. Re-run with -dry-run=false to execute with automatic LI rollback protection.")
		} else if res.After != nil {
			printRoverProfileSummary("After (Verified Read-Back)", res.After)
			if res.Verified {
				fmt.Printf("\n✅ VERIFIED: Applied %d register writes and confirmed TempComp=0, Equalise=0, and all voltage targets.\n", len(res.Executed))
			} else if res.RolledBack {
				fmt.Printf("\n⚠️ ROLLED BACK TO LI (code 4): %s\n", res.RollbackError)
			}
		}
	}
	return err
}
