package xiaomi

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/mimate/mimate/internal/provider"
)

var (
	htmlBreakRE  = regexp.MustCompile(`(?i)<(?:br\s*/?|/li|/p)>`)
	htmlTagRE    = regexp.MustCompile(`<[^>]+>`)
	multiSpaceRE = regexp.MustCompile(`\s+`)
)

// stripHTML removes HTML markup (such as <ul><li>... from OTA release notes)
// and normalizes whitespace into a clean single-line summary.
func stripHTML(s string) string {
	if s == "" {
		return ""
	}
	s = htmlBreakRE.ReplaceAllString(s, " · ")
	s = htmlTagRE.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = multiSpaceRE.ReplaceAllString(s, " ")
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "· ")
	return strings.TrimSpace(s)
}

// FetchTripMonths lists all year/month buckets with available cloud trip history.
func (c *Client) FetchTripMonths(ctx context.Context, sess provider.ServiceSession, vid string) ([]provider.TripYearMonths, error) {
	if vid == "" {
		return nil, ErrInvalidInput
	}
	var env struct {
		Code int `json:"code"`
		Data struct {
			List []struct {
				Year   interface{} `json:"year"`
				Months []string    `json:"months"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointTripQueryMonths, sess, map[string]string{"vid": vid}, &env); err != nil {
		return nil, err
	}
	if err := checkMobileOK(EndpointTripQueryMonths, env.Code); err != nil {
		return nil, err
	}
	out := make([]provider.TripYearMonths, 0, len(env.Data.List))
	for _, item := range env.Data.List {
		out = append(out, provider.TripYearMonths{
			Year:   stringifyScalar(item.Year),
			Months: item.Months,
		})
	}
	return out, nil
}

// FetchTripMonthStats retrieves aggregated mileage, energy breakdown, and AD stats for month (YYYYMM).
func (c *Client) FetchTripMonthStats(ctx context.Context, sess provider.ServiceSession, vid, month string) (provider.TripMonthStats, error) {
	if vid == "" {
		return provider.TripMonthStats{}, ErrInvalidInput
	}
	if month == "" {
		month = time.Now().In(chinaTZ).Format("200601")
	}
	var env struct {
		Code int `json:"code"`
		Data struct {
			CommonStats struct {
				MonthMileage interface{} `json:"monthMileage"`
				AvailDays    interface{} `json:"availDays"`
			} `json:"commonStats"`
			DayStats struct {
				DayMileages []struct {
					Date    interface{} `json:"date"`
					Mileage interface{} `json:"mileage"`
				} `json:"dayMileages"`
				MaxTripMileage  interface{} `json:"maxTripMileage"`
				MaxTripDuration interface{} `json:"maxTripDuration"`
			} `json:"dayStats"`
			EnergyStats struct {
				TotalEnergyConsumption interface{} `json:"totalEnergyConsumption"`
				AvgEnergyConsumption   interface{} `json:"avgEnergyConsumption"`
				BestEnergyConsumption  interface{} `json:"bestEnergyConsumption"`
				DrivingEnergyPercent   interface{} `json:"drivingEnergyPercent"`
				TempCtrlEnergyPercent  interface{} `json:"tempCtrlEnergyPercent"`
				DeviceEnergyPercent    interface{} `json:"deviceEnergyPercent"`
				OtherEnergyPercent     interface{} `json:"otherEnergyPercent"`
			} `json:"energyStats"`
			NOAStats struct {
				ADMileage   interface{} `json:"adMileage"`
				ADDuration  interface{} `json:"adDuration"`
				HNOAMileage interface{} `json:"hnoaMileage"`
				CNOAMileage interface{} `json:"cnoaMileage"`
				APACnt      interface{} `json:"apaCnt"`
				AVPCnt      interface{} `json:"avpCnt"`
			} `json:"noaStats"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointTripMonthStats, sess, map[string]string{"vid": vid, "month": month}, &env); err != nil {
		return provider.TripMonthStats{}, err
	}
	if err := checkMobileOK(EndpointTripMonthStats, env.Code); err != nil {
		return provider.TripMonthStats{}, err
	}
	setFloat := func(dst *float64, v interface{}) {
		if f := asFloatPtr(v); f != nil {
			*dst = *f
		}
	}
	setInt := func(dst *int, v interface{}) {
		if n, ok := asInt(v); ok {
			*dst = n
		}
	}
	out := provider.TripMonthStats{Month: month}
	setFloat(&out.TotalMileageKM, env.Data.CommonStats.MonthMileage)
	setInt(&out.AvailDays, env.Data.CommonStats.AvailDays)
	setFloat(&out.MaxTripMileageKM, env.Data.DayStats.MaxTripMileage)
	if ms := asFloatPtr(env.Data.DayStats.MaxTripDuration); ms != nil {
		out.MaxTripDurationSec = int64(*ms / 1000.0)
	}
	for _, dm := range env.Data.DayStats.DayMileages {
		var km float64
		if f := asFloatPtr(dm.Mileage); f != nil {
			km = *f
		}
		out.DailyMileages = append(out.DailyMileages, provider.DayMileage{Date: stringifyScalar(dm.Date), MileageKM: km})
	}
	setFloat(&out.TotalEnergyKWh, env.Data.EnergyStats.TotalEnergyConsumption)
	setFloat(&out.AvgEnergyPer100KM, env.Data.EnergyStats.AvgEnergyConsumption)
	setFloat(&out.BestEnergyPer100KM, env.Data.EnergyStats.BestEnergyConsumption)
	setFloat(&out.DrivingEnergyPct, env.Data.EnergyStats.DrivingEnergyPercent)
	setFloat(&out.TempCtrlEnergyPct, env.Data.EnergyStats.TempCtrlEnergyPercent)
	setFloat(&out.DeviceEnergyPct, env.Data.EnergyStats.DeviceEnergyPercent)
	setFloat(&out.OtherEnergyPct, env.Data.EnergyStats.OtherEnergyPercent)
	setFloat(&out.ADMileageKM, env.Data.NOAStats.ADMileage)
	if ms := asFloatPtr(env.Data.NOAStats.ADDuration); ms != nil {
		out.ADDurationSec = int64(*ms / 1000.0)
	}
	setFloat(&out.HNOAMileageKM, env.Data.NOAStats.HNOAMileage)
	setFloat(&out.CNOAMileageKM, env.Data.NOAStats.CNOAMileage)
	setInt(&out.APACount, env.Data.NOAStats.APACnt)
	setInt(&out.AVPCount, env.Data.NOAStats.AVPCnt)
	return out, nil
}

// FetchChargeMonthRange returns the earliest and latest year/month containing charging records.
func (c *Client) FetchChargeMonthRange(ctx context.Context, sess provider.ServiceSession, vid string) (provider.ChargeMonthRange, error) {
	if vid == "" {
		return provider.ChargeMonthRange{}, ErrInvalidInput
	}
	var env struct {
		Code int `json:"code"`
		Data struct {
			BeginYear  interface{} `json:"beginYear"`
			BeginMonth interface{} `json:"beginMonth"`
			EndYear    interface{} `json:"endYear"`
			EndMonth   interface{} `json:"endMonth"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointChargeQueryMonths, sess, map[string]string{"vid": vid}, &env); err != nil {
		return provider.ChargeMonthRange{}, err
	}
	if err := checkMobileOK(EndpointChargeQueryMonths, env.Code); err != nil {
		return provider.ChargeMonthRange{}, err
	}
	var out provider.ChargeMonthRange
	if n, ok := asInt(env.Data.BeginYear); ok {
		out.BeginYear = n
	}
	if n, ok := asInt(env.Data.BeginMonth); ok {
		out.BeginMonth = n
	}
	if n, ok := asInt(env.Data.EndYear); ok {
		out.EndYear = n
	}
	if n, ok := asInt(env.Data.EndMonth); ok {
		out.EndMonth = n
	}
	return out, nil
}

// FetchChargeMonthStats retrieves monthly charging energy, AC/DC split, and daily breakdown.
func (c *Client) FetchChargeMonthStats(ctx context.Context, sess provider.ServiceSession, vid, month string) (provider.ChargeMonthStats, error) {
	if vid == "" {
		return provider.ChargeMonthStats{}, ErrInvalidInput
	}
	if month == "" {
		month = time.Now().In(chinaTZ).Format("200601")
	}
	var env struct {
		Code int `json:"code"`
		Data struct {
			TotalChargeEnergy interface{} `json:"totalChargeEnergy"`
			TotalPrice        interface{} `json:"totalPrice"`
			TotalACEnergy     interface{} `json:"totalAcEnergy"`
			TotalDCEnergy     interface{} `json:"totalDcEnergy"`
			DayDetails        []struct {
				Day      interface{} `json:"day"`
				ACEnergy interface{} `json:"acEnergy"`
				DCEnergy interface{} `json:"dcEnergy"`
			} `json:"dayDetails"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointChargeMonthStats, sess, map[string]string{"vid": vid, "month": month}, &env); err != nil {
		return provider.ChargeMonthStats{}, err
	}
	if err := checkMobileOK(EndpointChargeMonthStats, env.Code); err != nil {
		return provider.ChargeMonthStats{}, err
	}
	out := provider.ChargeMonthStats{Month: month}
	if f := asFloatPtr(env.Data.TotalChargeEnergy); f != nil {
		out.TotalEnergyKWh = *f
	}
	if f := asFloatPtr(env.Data.TotalPrice); f != nil {
		out.TotalPriceRMB = *f
	}
	if f := asFloatPtr(env.Data.TotalACEnergy); f != nil {
		out.ACEnergyKWh = *f
	}
	if f := asFloatPtr(env.Data.TotalDCEnergy); f != nil {
		out.DCEnergyKWh = *f
	}
	for _, d := range env.Data.DayDetails {
		day, _ := asInt(d.Day)
		out.DayDetails = append(out.DayDetails, provider.ChargeDayStat{
			Day:         day,
			ACEnergyKWh: asFloatPtr(d.ACEnergy),
			DCEnergyKWh: asFloatPtr(d.DCEnergy),
		})
	}
	return out, nil
}

// FetchChargeYearStats retrieves yearly charging energy, AC/DC split, and monthly breakdown.
func (c *Client) FetchChargeYearStats(ctx context.Context, sess provider.ServiceSession, vid, year string) (provider.ChargeYearStats, error) {
	if vid == "" {
		return provider.ChargeYearStats{}, ErrInvalidInput
	}
	if year == "" {
		year = time.Now().In(chinaTZ).Format("2006")
	}
	var env struct {
		Code int `json:"code"`
		Data struct {
			TotalChargeEnergy interface{} `json:"totalChargeEnergy"`
			TotalPrice        interface{} `json:"totalPrice"`
			TotalACEnergy     interface{} `json:"totalAcEnergy"`
			TotalDCEnergy     interface{} `json:"totalDcEnergy"`
			MonthDetails      []struct {
				Month    interface{} `json:"month"`
				ACEnergy interface{} `json:"acEnergy"`
				DCEnergy interface{} `json:"dcEnergy"`
			} `json:"monthDetails"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointChargeYearStats, sess, map[string]string{"vid": vid, "year": year}, &env); err != nil {
		return provider.ChargeYearStats{}, err
	}
	if err := checkMobileOK(EndpointChargeYearStats, env.Code); err != nil {
		return provider.ChargeYearStats{}, err
	}
	out := provider.ChargeYearStats{Year: year}
	if f := asFloatPtr(env.Data.TotalChargeEnergy); f != nil {
		out.TotalEnergyKWh = *f
	}
	if f := asFloatPtr(env.Data.TotalPrice); f != nil {
		out.TotalPriceRMB = *f
	}
	if f := asFloatPtr(env.Data.TotalACEnergy); f != nil {
		out.ACEnergyKWh = *f
	}
	if f := asFloatPtr(env.Data.TotalDCEnergy); f != nil {
		out.DCEnergyKWh = *f
	}
	for _, m := range env.Data.MonthDetails {
		mv, _ := asInt(m.Month)
		out.MonthDetails = append(out.MonthDetails, provider.ChargeMonthBreakdown{
			Month:       mv,
			ACEnergyKWh: asFloatPtr(m.ACEnergy),
			DCEnergyKWh: asFloatPtr(m.DCEnergy),
		})
	}
	return out, nil
}

// FetchChargePriceConfig reads the vehicle's default and custom AC/DC charging prices.
func (c *Client) FetchChargePriceConfig(ctx context.Context, sess provider.ServiceSession, vid string) (provider.ChargePriceConfig, error) {
	if vid == "" {
		return provider.ChargePriceConfig{}, ErrInvalidInput
	}
	var env struct {
		Code int `json:"code"`
		Data struct {
			DefaultDCPrice   interface{} `json:"defaultDcPrice"`
			DefaultACPrice   interface{} `json:"defaultAcPrice"`
			UseCustomACPrice bool        `json:"useCustomAcPrice"`
			UseCustomDCPrice bool        `json:"useCustomDcPrice"`
			CustomACPrice    interface{} `json:"customAcPrice"`
			CustomDCPrice    interface{} `json:"customDcPrice"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointChargePrice, sess, map[string]string{"vid": vid}, &env); err != nil {
		return provider.ChargePriceConfig{}, err
	}
	if err := checkMobileOK(EndpointChargePrice, env.Code); err != nil {
		return provider.ChargePriceConfig{}, err
	}
	out := provider.ChargePriceConfig{
		UseCustomACPrice: env.Data.UseCustomACPrice,
		UseCustomDCPrice: env.Data.UseCustomDCPrice,
	}
	if f := asFloatPtr(env.Data.DefaultACPrice); f != nil {
		out.DefaultACPrice = *f
	}
	if f := asFloatPtr(env.Data.DefaultDCPrice); f != nil {
		out.DefaultDCPrice = *f
	}
	if f := asFloatPtr(env.Data.CustomACPrice); f != nil {
		out.CustomACPrice = *f
	}
	if f := asFloatPtr(env.Data.CustomDCPrice); f != nil {
		out.CustomDCPrice = *f
	}
	return out, nil
}

type rawADPeriodItem struct {
	Date             string      `json:"date"`
	HumanMileage     interface{} `json:"humanMileage"`
	ADMileage        interface{} `json:"adMileage"`
	TotalMileage     interface{} `json:"totalMileage"`
	ADMileagePercent interface{} `json:"adMileagePercent"`
}

func convertADPeriodItems(items []rawADPeriodItem) []provider.ADPeriodPoint {
	out := make([]provider.ADPeriodPoint, 0, len(items))
	for _, it := range items {
		pt := provider.ADPeriodPoint{Date: it.Date}
		if f := asFloatPtr(it.HumanMileage); f != nil {
			pt.HumanMileageKM = *f
		}
		if f := asFloatPtr(it.ADMileage); f != nil {
			pt.ADMileageKM = *f
		}
		if f := asFloatPtr(it.TotalMileage); f != nil {
			pt.TotalMileageKM = *f
		}
		if f := asFloatPtr(it.ADMileagePercent); f != nil {
			pt.ADMileagePct = *f
		}
		out = append(out, pt)
	}
	return out
}

// FetchADPeriodData retrieves 30-day, 12-week, and 12-month AD vs manual mileage series.
// EVAD endpoints signal success with code == 100000.
func (c *Client) FetchADPeriodData(ctx context.Context, sess provider.ServiceSession, vid string) (provider.ADPeriodData, error) {
	if vid == "" {
		return provider.ADPeriodData{}, ErrInvalidInput
	}
	var env struct {
		Code int `json:"code"`
		Data struct {
			VID         string            `json:"vid"`
			DayAdData   []rawADPeriodItem `json:"dayAdData"`
			WeekAdData  []rawADPeriodItem `json:"weekAdData"`
			MonthAdData []rawADPeriodItem `json:"monthAdData"`
		} `json:"data"`
	}
	if err := c.postEVAD(ctx, EndpointEVADPeriod, vid, sess, map[string]string{"vid": vid}, &env); err != nil {
		return provider.ADPeriodData{}, err
	}
	if env.Code != 100000 {
		return provider.ADPeriodData{}, fmt.Errorf("%w: %s code %d", ErrInvalidResponse, EndpointEVADPeriod, env.Code)
	}
	return provider.ADPeriodData{
		VID:       vid,
		DayData:   convertADPeriodItems(env.Data.DayAdData),
		WeekData:  convertADPeriodItems(env.Data.WeekAdData),
		MonthData: convertADPeriodItems(env.Data.MonthAdData),
	}, nil
}

// FetchVehicleConfigs returns the vehicle hardware/option configuration dictionary.
func (c *Client) FetchVehicleConfigs(ctx context.Context, sess provider.ServiceSession, vid string) ([]provider.VehicleConfigItem, error) {
	if vid == "" {
		return nil, ErrInvalidInput
	}
	body := ProfileFor(sess.DeviceProfile).BodyMap()
	body["vid"] = vid
	var env struct {
		Code int `json:"code"`
		Data struct {
			ConfigItems []struct {
				Number      int         `json:"number"`
				Value       interface{} `json:"value"`
				Desc        string      `json:"desc"`
				ChineseDesc string      `json:"chineseDesc"`
			} `json:"configItems"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointCarConfigs, sess, body, &env); err != nil {
		return nil, err
	}
	if err := checkMobileOK(EndpointCarConfigs, env.Code); err != nil {
		return nil, err
	}
	out := make([]provider.VehicleConfigItem, 0, len(env.Data.ConfigItems))
	for _, it := range env.Data.ConfigItems {
		out = append(out, provider.VehicleConfigItem{
			Number:      it.Number,
			Value:       stringifyScalar(it.Value),
			Desc:        it.Desc,
			ChineseDesc: it.ChineseDesc,
		})
	}
	return out, nil
}

// FetchOTADetails combines OTA version, release notes, and pending upgrade task status.
func (c *Client) FetchOTADetails(ctx context.Context, sess provider.ServiceSession, vid string) (provider.OTADetails, error) {
	status, err := c.FetchOTAStatus(ctx, sess, vid)
	if err != nil {
		return provider.OTADetails{}, err
	}
	out := provider.OTADetails{
		DisplayVersion: status.DisplayVersion,
		PackageName:    status.PackageName,
	}

	prof := ProfileFor(sess.DeviceProfile)
	baseQuery := func() url.Values {
		q := url.Values{}
		q.Set("vid", vid)
		q.Set("deviceOsType", prof.OS)
		q.Set("deviceOsVersion", prof.OSVersion)
		q.Set("deviceAppVersion", prof.AppVersion)
		q.Set("deviceModel", prof.Model)
		q.Set("deviceVendor", prof.Vendor)
		return q
	}

	descQ := baseQuery()
	if status.PackageName != "" {
		descQ.Set("swbPackageName", status.PackageName)
	}
	if status.DisplayVersion != "" {
		descQ.Set("displayVersion", status.DisplayVersion)
	}
	var descEnv struct {
		Code int `json:"code"`
		Data struct {
			ShortDescription    string `json:"shortDescription"`
			DetailedDescription string `json:"detailedDescription"`
		} `json:"data"`
	}
	if err := c.getMobile(ctx, EndpointOTAUpgradeDesc, descQ, sess, &descEnv); err == nil && (descEnv.Code == 0 || descEnv.Code == 200) {
		out.ShortDescription = stripHTML(descEnv.Data.ShortDescription)
		out.DetailedDescriptionURL = descEnv.Data.DetailedDescription
	}

	var taskEnv struct {
		Code int                    `json:"code"`
		Data map[string]interface{} `json:"data"`
	}
	if err := c.getMobile(ctx, EndpointOTAUpgradeTask, baseQuery(), sess, &taskEnv); err == nil && (taskEnv.Code == 0 || taskEnv.Code == 200) && len(taskEnv.Data) > 0 {
		out.HasPendingTask = true
		out.PendingTaskRaw = taskEnv.Data
	}
	return out, nil
}

// FetchSentryEventTotal returns read-only total and daily sentry event counters.
func (c *Client) FetchSentryEventTotal(ctx context.Context, sess provider.ServiceSession, vid string) (provider.SentryEventTotal, error) {
	if vid == "" {
		return provider.SentryEventTotal{}, ErrInvalidInput
	}
	body := ProfileFor(sess.DeviceProfile).BodyMap()
	body["vid"] = vid
	var env struct {
		Code int `json:"code"`
		Data struct {
			Count    int `json:"count"`
			DayCount int `json:"dayCount"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointSentryEventTotal, sess, body, &env); err != nil {
		return provider.SentryEventTotal{}, err
	}
	if err := checkMobileOK(EndpointSentryEventTotal, env.Code); err != nil {
		return provider.SentryEventTotal{}, err
	}
	return provider.SentryEventTotal{
		TotalCount: env.Data.Count,
		DayCount:   env.Data.DayCount,
	}, nil
}

// ListHomeChargerVehicles lists vehicles bound to a Xiaomi wallbox charger.
func (c *Client) ListHomeChargerVehicles(ctx context.Context, sess provider.ServiceSession, equipmentID string) ([]provider.HomeChargerVehicle, error) {
	if equipmentID == "" {
		return nil, ErrInvalidInput
	}
	body := ProfileFor(sess.DeviceProfile).BodyMap()
	body["equipmentId"] = equipmentID
	var env struct {
		Code int `json:"code"`
		Data struct {
			CarList []struct {
				VID      string `json:"vid"`
				VIN      string `json:"vin"`
				Name     string `json:"name"`
				CarPlate string `json:"carPlate"`
				Status   int    `json:"status"`
			} `json:"carList"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointHomePileCarList, sess, body, &env); err != nil {
		return nil, err
	}
	if err := checkMobileOK(EndpointHomePileCarList, env.Code); err != nil {
		return nil, err
	}
	out := make([]provider.HomeChargerVehicle, 0, len(env.Data.CarList))
	for _, car := range env.Data.CarList {
		out = append(out, provider.HomeChargerVehicle{
			VID:    car.VID,
			VIN:    car.VIN,
			Name:   car.Name,
			Plate:  car.CarPlate,
			Status: car.Status,
		})
	}
	return out, nil
}

func extractRichTextTitle(raw interface{}) string {
	switch t := raw.(type) {
	case string:
		return t
	case []interface{}:
		var b strings.Builder
		for _, elem := range t {
			if m, ok := elem.(map[string]interface{}); ok {
				if txt, ok := m["text"].(string); ok {
					b.WriteString(txt)
				}
			}
		}
		return b.String()
	default:
		return ""
	}
}

type rawReminderRecord struct {
	ReminderID interface{} `json:"reminderId"`
	Time       interface{} `json:"time"`
	HasUnread  bool        `json:"hasUnread"`
	Content    struct {
		Title       interface{} `json:"title"`
		Description string      `json:"description"`
		RouterDesc  string      `json:"routerDesc"`
	} `json:"content"`
}

// ListServiceReminders merges service todoList and reminderList deduplicated by reminderId.
func (c *Client) ListServiceReminders(ctx context.Context, sess provider.ServiceSession, vid string) ([]provider.ServiceReminder, error) {
	if vid == "" {
		return nil, ErrInvalidInput
	}
	var todoEnv struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Records []rawReminderRecord `json:"records"`
		} `json:"data"`
	}
	if err := c.postRetailReadOnly(ctx, EndpointServiceTodoList, sess, []map[string]string{{"vid": vid}}, &todoEnv); err != nil {
		return nil, err
	}
	if todoEnv.Code != 0 {
		return nil, fmt.Errorf("%w: %s code %d (%s)", ErrInvalidResponse, EndpointServiceTodoList, todoEnv.Code, todoEnv.Message)
	}

	var remEnv struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Records []rawReminderRecord `json:"records"`
		} `json:"data"`
	}
	remErr := c.postRetailReadOnly(ctx, EndpointServiceReminders, sess, []map[string]interface{}{{"vid": vid, "limit": 20, "offset": 0}}, &remEnv)

	seen := make(map[string]bool)
	var out []provider.ServiceReminder
	appendRecords := func(records []rawReminderRecord) {
		for _, r := range records {
			id := stringifyScalar(r.ReminderID)
			if id != "" && seen[id] {
				continue
			}
			if id != "" {
				seen[id] = true
			}
			out = append(out, provider.ServiceReminder{
				ReminderID:  id,
				DueAt:       parseXiaomiTime(r.Time),
				HasUnread:   r.HasUnread,
				Title:       extractRichTextTitle(r.Content.Title),
				Description: r.Content.Description,
				ActionLabel: r.Content.RouterDesc,
			})
		}
	}
	appendRecords(todoEnv.Data.Records)
	if remErr == nil && remEnv.Code == 0 {
		appendRecords(remEnv.Data.Records)
	}
	return out, nil
}

type rawEquityGroup struct {
	BenefitGroupID interface{}       `json:"benefitGroupId"`
	BenefitType    interface{}       `json:"benefitType"`
	Title          string            `json:"title"`
	SubTitle       string            `json:"subTitle"`
	StatusText     string            `json:"statusText"`
	Status         int               `json:"status"`
	StartTime      interface{}       `json:"startTime"`
	EndTime        interface{}       `json:"endTime"`
	BenefitList    []json.RawMessage `json:"benefitList"`
}

func convertEquityGroup(g rawEquityGroup) provider.EquityPackage {
	pkg := provider.EquityPackage{
		BenefitGroupID: stringifyScalar(g.BenefitGroupID),
		BenefitType:    stringifyScalar(g.BenefitType),
		Title:          g.Title,
		SubTitle:       g.SubTitle,
		StatusText:     g.StatusText,
		Status:         g.Status,
		ItemCount:      len(g.BenefitList),
	}
	if ts := parseXiaomiTime(g.StartTime); !ts.IsZero() {
		pkg.StartedAt = &ts
	}
	if ts := parseXiaomiTime(g.EndTime); !ts.IsZero() {
		pkg.EndedAt = &ts
	}
	return pkg
}

// ListEquityPackages returns base, service-package, and insurance benefit groups for a vehicle.
func (c *Client) ListEquityPackages(ctx context.Context, sess provider.ServiceSession, vid string) ([]provider.EquityPackage, error) {
	if vid == "" {
		return nil, ErrInvalidInput
	}
	body := []map[string]string{{"vid": vid, "version": "NEW_1"}}
	var env struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			BaseBenefit           *rawEquityGroup  `json:"baseBenefit"`
			ServicePackageBenefit []rawEquityGroup `json:"servicePackageBenefit"`
			InsureBenefit         []rawEquityGroup `json:"insureBenefit"`
		} `json:"data"`
	}
	if err := c.postRetailReadOnly(ctx, EndpointEquityPackages, sess, body, &env); err != nil {
		return nil, err
	}
	if env.Code != 0 {
		return nil, fmt.Errorf("%w: %s code %d (%s)", ErrInvalidResponse, EndpointEquityPackages, env.Code, env.Message)
	}
	var out []provider.EquityPackage
	if env.Data.BaseBenefit != nil && env.Data.BaseBenefit.Title != "" {
		out = append(out, convertEquityGroup(*env.Data.BaseBenefit))
	}
	for _, g := range env.Data.ServicePackageBenefit {
		out = append(out, convertEquityGroup(g))
	}
	for _, g := range env.Data.InsureBenefit {
		out = append(out, convertEquityGroup(g))
	}
	return out, nil
}
