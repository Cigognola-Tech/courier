package orange

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/buger/jsonparser"
	"github.com/gomodule/redigo/redis"
	"github.com/nyaruka/courier"
	"github.com/nyaruka/courier/handlers"
	"github.com/pkg/errors"
)

const (
	configSenderName          = "sender_name"
	configCountrySenderNumber = "country_sender_number"
)

// countrySenderNumbers maps ISO2 country codes to Orange API country_sender_number values
var countrySenderNumbers = map[string]string{
	"BW": "+2670000",
	"BF": "+2260000",
	"CM": "+2370000",
	"CI": "+2250000",
	"GN": "+2240000",
	"GW": "+2450000",
	"CD": "+2430000",
	"JO": "+9620000",
	"LR": "+2310000",
	"ML": "+2230000",
	"MG": "+2610000",
	"SN": "+2210000",
	"TN": "+2160000",
}

var (
	apiBaseURL = "https://api.orange.com"
)

func init() {
	courier.RegisterHandler(newHandler())
}

type handler struct {
	handlers.BaseHandler

	fetchTokenMutex sync.Mutex
}

func newHandler() courier.ChannelHandler {
	return &handler{
		BaseHandler:     handlers.NewBaseHandler(courier.ChannelType("OR"), "Orange"),
		fetchTokenMutex: sync.Mutex{},
	}
}

// Initialize implements courier.ChannelHandler
func (h *handler) Initialize(s courier.Server) error {
	h.SetServer(s)
	s.AddHandlerRoute(h, http.MethodPost, "receive", courier.ChannelLogTypeMsgReceive, handlers.JSONPayload(h, h.receiveMessage))
	s.AddHandlerRoute(h, http.MethodPost, "status", courier.ChannelLogTypeMsgStatus, handlers.JSONPayload(h, h.receiveStatus))
	return nil
}

type moPayload struct {
	InboundSMSMessageNotification struct {
		CallbackData      string `json:"callbackData"`
		InboundSMSMessage struct {
			DateTime           string `json:"dateTime"`
			DestinationAddress string `json:"destinationAddress" validate:"required"`
			MessageID          string `json:"messageId" validate:"required"`
			Message            string `json:"message" validate:"required"`
			SenderAddress      string `json:"senderAddress"`
		} `json:"inboundSMSMessage" validate:"required"`
	} `json:"inboundSMSMessageNotification" validate:"required"`
}

func (h *handler) receiveMessage(ctx context.Context, channel courier.Channel, w http.ResponseWriter, r *http.Request, payload *moPayload, clog *courier.ChannelLog) ([]courier.Event, error) {
	msgPayload := payload.InboundSMSMessageNotification.InboundSMSMessage

	sender := strings.TrimPrefix(msgPayload.SenderAddress, "tel:")
	if sender == "" {
		return nil, handlers.WriteAndLogRequestError(ctx, h, channel, w, r, fmt.Errorf("missing senderAddress"))
	}

	urn, err := handlers.StrictTelForCountry(sender, channel.Country())
	if err != nil {
		return nil, handlers.WriteAndLogRequestError(ctx, h, channel, w, r, err)
	}

	msg := h.Backend().NewIncomingMsg(channel, urn, msgPayload.Message, msgPayload.MessageID, clog)

	if msgPayload.DateTime != "" {
		date, err := time.Parse("2006-01-02 15:04:05", msgPayload.DateTime)
		if err == nil {
			msg.WithReceivedOn(date.UTC())
		}
	}

	return handlers.WriteMsgsAndResponse(ctx, h, []courier.MsgIn{msg}, w, r, clog)
}

type statusPayload struct {
	DeliveryInfoNotification struct {
		CallbackData string `json:"callbackData" validate:"required"`
		DeliveryInfo struct {
			Address        string `json:"address"`
			DeliveryStatus string `json:"deliveryStatus" validate:"required"`
		} `json:"deliveryInfo" validate:"required"`
	} `json:"deliveryInfoNotification" validate:"required"`
}

var statusMapping = map[string]courier.MsgStatus{
	"DeliveredToTerminal":              courier.MsgStatusDelivered,
	"DeliveredToNetwork":               courier.MsgStatusSent,
	"DeliveryUncertain":                courier.MsgStatusSent,
	"DeliveryImpossible":               courier.MsgStatusFailed,
	"MessageWaiting":                   courier.MsgStatusWired,
	"DeliveryNotificationNotSupported": courier.MsgStatusWired,
}

func (h *handler) receiveStatus(ctx context.Context, channel courier.Channel, w http.ResponseWriter, r *http.Request, payload *statusPayload, clog *courier.ChannelLog) ([]courier.Event, error) {
	externalID := payload.DeliveryInfoNotification.CallbackData
	deliveryStatus := payload.DeliveryInfoNotification.DeliveryInfo.DeliveryStatus

	msgStatus, found := statusMapping[deliveryStatus]
	if !found {
		return nil, handlers.WriteAndLogRequestError(ctx, h, channel, w, r,
			fmt.Errorf("unknown status '%s'", deliveryStatus))
	}

	if msgStatus == courier.MsgStatusWired {
		return nil, handlers.WriteAndLogRequestIgnored(ctx, h, channel, w, r, "no status change, ignored")
	}

	status := h.Backend().NewStatusUpdateByExternalID(channel, externalID, msgStatus, clog)
	return handlers.WriteMsgStatusAndResponse(ctx, h, channel, status, w, r)
}

type mtPayload struct {
	OutboundSMSMessageRequest struct {
		Address                string `json:"address"`
		SenderAddress          string `json:"senderAddress"`
		SenderName             string `json:"senderName,omitempty"`
		ClientCorrelator       string `json:"clientCorrelator,omitempty"`
		OutboundSMSTextMessage struct {
			Message string `json:"message"`
		} `json:"outboundSMSTextMessage"`
	} `json:"outboundSMSMessageRequest"`
}

// Send implements courier.ChannelHandler
func (h *handler) Send(ctx context.Context, msg courier.MsgOut, clog *courier.ChannelLog) (courier.StatusUpdate, error) {
	accessToken, err := h.getAccessToken(ctx, msg.Channel(), clog)
	if err != nil {
		return nil, err
	}

	status := h.Backend().NewStatusUpdate(msg.Channel(), msg.ID(), courier.MsgStatusErrored, clog)

	countrySenderNumber := resolveCountrySenderNumber(msg.Channel())
	if countrySenderNumber == "" {
		return nil, fmt.Errorf("missing country_sender_number for OR channel")
	}

	senderAddress := buildTelAddress(countrySenderNumber)
	sendURL := fmt.Sprintf("%s/smsmessaging/v1/outbound/%s/requests", apiBaseURL, url.QueryEscape(senderAddress))

	payload := &mtPayload{}
	payload.OutboundSMSMessageRequest.Address = buildTelAddress(msg.URN().Path())
	payload.OutboundSMSMessageRequest.SenderAddress = senderAddress
	payload.OutboundSMSMessageRequest.ClientCorrelator = msg.ID().String()
	payload.OutboundSMSMessageRequest.OutboundSMSTextMessage.Message = handlers.GetTextAndAttachments(msg)

	senderName := msg.Channel().StringConfigForKey(configSenderName, "")
	if senderName != "" {
		payload.OutboundSMSMessageRequest.SenderName = senderName
	}

	requestBody := &bytes.Buffer{}
	if err := json.NewEncoder(requestBody).Encode(payload); err != nil {
		return nil, err
	}

	req, err := http.NewRequest(http.MethodPost, sendURL, requestBody)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", accessToken))

	resp, respBody, err := h.RequestHTTP(req, clog)
	if err != nil || resp.StatusCode/100 != 2 {
		return status, nil
	}

	externalID := extractResourceID(respBody, resp.Header.Get("Location"))
	if externalID == "" {
		clog.Error(courier.ErrorResponseValueMissing("resourceURL"))
		return status, nil
	}

	status.SetExternalID(externalID)
	status.SetStatus(courier.MsgStatusWired)
	return status, nil
}

func resolveCountrySenderNumber(channel courier.Channel) string {
	if number := channel.StringConfigForKey(configCountrySenderNumber, ""); number != "" {
		return number
	}
	if number, ok := countrySenderNumbers[channel.Country()]; ok {
		return number
	}
	return ""
}

func buildTelAddress(number string) string {
	number = strings.TrimPrefix(number, "tel:")
	if !strings.HasPrefix(number, "+") {
		number = "+" + number
	}
	return "tel:" + number
}

func extractResourceID(respBody []byte, locationHeader string) string {
	resourceURL, err := jsonparser.GetString(respBody, "outboundSMSMessageRequest", "resourceURL")
	if err != nil || resourceURL == "" {
		resourceURL = locationHeader
	}
	if resourceURL == "" {
		return ""
	}
	return path.Base(resourceURL)
}

func (h *handler) RedactValues(ch courier.Channel) []string {
	return []string{
		ch.StringConfigForKey(courier.ConfigAPIKey, ""),
		ch.StringConfigForKey(courier.ConfigAuthToken, ""),
	}
}

func (h *handler) getAccessToken(ctx context.Context, channel courier.Channel, clog *courier.ChannelLog) (string, error) {
	rc := h.Backend().RedisPool().Get()
	defer rc.Close()

	tokenKey := fmt.Sprintf("channel-token:%s", channel.UUID())

	h.fetchTokenMutex.Lock()
	defer h.fetchTokenMutex.Unlock()

	token, err := redis.String(rc.Do("GET", tokenKey))
	if err != nil && err != redis.ErrNil {
		return "", errors.Wrap(err, "error reading cached access token")
	}
	if token != "" {
		return token, nil
	}

	token, expires, err := h.fetchAccessToken(ctx, channel, clog)
	if err != nil {
		return "", errors.Wrap(err, "error fetching new access token")
	}

	_, err = rc.Do("SET", tokenKey, token, "EX", int(expires/time.Second))
	if err != nil {
		return "", errors.Wrap(err, "error updating cached access token")
	}

	return token, nil
}

func (h *handler) fetchAccessToken(ctx context.Context, channel courier.Channel, clog *courier.ChannelLog) (string, time.Duration, error) {
	clientID := channel.StringConfigForKey(courier.ConfigAPIKey, "")
	clientSecret := channel.StringConfigForKey(courier.ConfigAuthToken, "")
	if clientID == "" || clientSecret == "" {
		return "", 0, fmt.Errorf("missing client_id or client_secret for OR channel")
	}

	form := url.Values{
		"grant_type": []string{"client_credentials"},
	}

	tokenURL := fmt.Sprintf("%s/oauth/v3/token", apiBaseURL)
	req, err := http.NewRequest(http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.SetBasicAuth(clientID, clientSecret)

	resp, respBody, err := h.RequestHTTP(req, clog)
	if err != nil || resp.StatusCode/100 != 2 {
		return "", 0, err
	}

	token, err := jsonparser.GetString(respBody, "access_token")
	if err != nil {
		clog.Error(courier.ErrorResponseValueMissing("access_token"))
		return "", 0, err
	}

	expiration := 3600
	if expirationStr, err := jsonparser.GetString(respBody, "expires_in"); err == nil {
		if parsed, err := strconv.Atoi(expirationStr); err == nil && parsed > 0 {
			expiration = parsed
		}
	} else if expirationInt, err := jsonparser.GetInt(respBody, "expires_in"); err == nil && expirationInt > 0 {
		expiration = int(expirationInt)
	}

	// refresh slightly before expiry
	if expiration > 60 {
		expiration -= 60
	}

	return token, time.Second * time.Duration(expiration), nil
}
