package orange

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/nyaruka/courier"
	. "github.com/nyaruka/courier/handlers"
	"github.com/nyaruka/courier/test"
)

var testChannels = []courier.Channel{
	test.NewMockChannel(
		"8eb23e93-5ecb-45ba-b726-3b064e0c56ab",
		"OR",
		"9991",
		"CI",
		map[string]any{
			courier.ConfigAPIKey:      "orange-client-id",
			courier.ConfigAuthToken:   "orange-client-secret",
			configCountrySenderNumber: "+2250000",
		},
	),
}

var (
	receiveURL = "/c/or/8eb23e93-5ecb-45ba-b726-3b064e0c56ab/receive"
	statusURL  = "/c/or/8eb23e93-5ecb-45ba-b726-3b064e0c56ab/status"
)

var helloMsg = `{
	"inboundSMSMessageNotification": {
		"callbackData": "unused",
		"inboundSMSMessage": {
			"dateTime": "2024-03-14 11:46:04",
			"destinationAddress": "tel:+2250000",
			"messageId": "mo-12345",
			"message": "Hello there",
			"messageType": "text",
			"senderAddress": "tel:+22507099573"
		}
	}
}`

var invalidURN = `{
	"inboundSMSMessageNotification": {
		"callbackData": "unused",
		"inboundSMSMessage": {
			"dateTime": "2024-03-14 11:46:04",
			"destinationAddress": "tel:+2250000",
			"messageId": "mo-12345",
			"message": "Hello there",
			"senderAddress": "tel:foobar"
		}
	}
}`

var validStatus = `{
	"deliveryInfoNotification": {
		"callbackData": "f42f42e0-2347-42ee-b027-2f882f7fa447",
		"deliveryInfo": {
			"address": "tel:+22507099573",
			"deliveryStatus": "DeliveredToTerminal"
		}
	}
}`

var sentStatus = `{
	"deliveryInfoNotification": {
		"callbackData": "f42f42e0-2347-42ee-b027-2f882f7fa447",
		"deliveryInfo": {
			"address": "tel:+22507099573",
			"deliveryStatus": "DeliveredToNetwork"
		}
	}
}`

var failedStatus = `{
	"deliveryInfoNotification": {
		"callbackData": "f42f42e0-2347-42ee-b027-2f882f7fa447",
		"deliveryInfo": {
			"address": "tel:+22507099573",
			"deliveryStatus": "DeliveryImpossible"
		}
	}
}`

var ignoredStatus = `{
	"deliveryInfoNotification": {
		"callbackData": "f42f42e0-2347-42ee-b027-2f882f7fa447",
		"deliveryInfo": {
			"address": "tel:+22507099573",
			"deliveryStatus": "MessageWaiting"
		}
	}
}`

var unknownStatus = `{
	"deliveryInfoNotification": {
		"callbackData": "f42f42e0-2347-42ee-b027-2f882f7fa447",
		"deliveryInfo": {
			"address": "tel:+22507099573",
			"deliveryStatus": "blabla"
		}
	}
}`

var testCases = []IncomingTestCase{
	{
		Label:                "Receive Valid Message",
		URL:                  receiveURL,
		Data:                 helloMsg,
		ExpectedRespStatus:   200,
		ExpectedBodyContains: "Accepted",
		ExpectedMsgText:      Sp("Hello there"),
		ExpectedURN:          "tel:+22507099573",
		ExpectedExternalID:   "mo-12345",
		ExpectedDate:         time.Date(2024, time.March, 14, 11, 46, 4, 0, time.UTC),
	},
	{
		Label:                "Receive invalid URN Message",
		URL:                  receiveURL,
		Data:                 invalidURN,
		ExpectedRespStatus:   400,
		ExpectedBodyContains: "phone number supplied is not a number",
	},
	{
		Label:                "Receive Valid Delivered Status",
		URL:                  statusURL,
		Data:                 validStatus,
		ExpectedRespStatus:   200,
		ExpectedBodyContains: `"status":"D"`,
		ExpectedStatuses: []ExpectedStatus{
			{ExternalID: "f42f42e0-2347-42ee-b027-2f882f7fa447", Status: courier.MsgStatusDelivered},
		},
	},
	{
		Label:                "Receive Valid Sent Status",
		URL:                  statusURL,
		Data:                 sentStatus,
		ExpectedRespStatus:   200,
		ExpectedBodyContains: `"status":"S"`,
		ExpectedStatuses: []ExpectedStatus{
			{ExternalID: "f42f42e0-2347-42ee-b027-2f882f7fa447", Status: courier.MsgStatusSent},
		},
	},
	{
		Label:                "Receive Failed Status",
		URL:                  statusURL,
		Data:                 failedStatus,
		ExpectedRespStatus:   200,
		ExpectedBodyContains: `"status":"F"`,
		ExpectedStatuses: []ExpectedStatus{
			{ExternalID: "f42f42e0-2347-42ee-b027-2f882f7fa447", Status: courier.MsgStatusFailed},
		},
	},
	{
		Label:                "Receive ignored Status",
		URL:                  statusURL,
		Data:                 ignoredStatus,
		ExpectedRespStatus:   200,
		ExpectedBodyContains: `Ignored`,
	},
	{
		Label:                "Receive unknown Status",
		URL:                  statusURL,
		Data:                 unknownStatus,
		ExpectedRespStatus:   400,
		ExpectedBodyContains: "unknown status",
	},
}

func TestIncoming(t *testing.T) {
	RunIncomingTestCases(t, testChannels, newHandler(), testCases)
}

func BenchmarkHandler(b *testing.B) {
	RunChannelBenchmarks(b, testChannels, newHandler(), testCases)
}

func setSendURL(s *httptest.Server, h courier.ChannelHandler, c courier.Channel, m courier.MsgOut) {
	apiBaseURL = s.URL
}

func setupBackend(mb *test.MockBackend) {
	rc := mb.RedisPool().Get()
	defer rc.Close()
	rc.Do("SET", "channel-token:8eb23e93-5ecb-45ba-b726-3b064e0c56ab", "ACCESS_TOKEN")
}

var defaultSendTestCases = []OutgoingTestCase{
	{
		Label:              "Plain Send",
		MsgText:            "Simple Message ☺",
		MsgURN:             "tel:+22507099573",
		ExpectedMsgStatus:  "W",
		ExpectedExternalID: "f42f42e0-2347-42ee-b027-2f882f7fa447",
		MockResponseBody: `{
			"outboundSMSMessageRequest": {
				"resourceURL": "https://api.orange.com/smsmessaging/v1/outbound/tel:+2250000/requests/f42f42e0-2347-42ee-b027-2f882f7fa447"
			}
		}`,
		MockResponseStatus: 201,
		ExpectedHeaders: map[string]string{
			"Content-Type":  "application/json",
			"Accept":        "application/json",
			"Authorization": "Bearer ACCESS_TOKEN",
		},
		ExpectedRequestBody: `{"outboundSMSMessageRequest":{"address":"tel:+22507099573","senderAddress":"tel:+2250000","clientCorrelator":"10","outboundSMSTextMessage":{"message":"Simple Message ☺"}}}`,
		SendPrep:            setSendURL,
	},
	{
		Label:              "Send Attachment",
		MsgText:            "My pic!",
		MsgURN:             "tel:+22507099573",
		MsgAttachments:     []string{"image/jpeg:https://foo.bar/image.jpg"},
		ExpectedMsgStatus:  "W",
		ExpectedExternalID: "f42f42e0-2347-42ee-b027-2f882f7fa447",
		MockResponseBody: `{
			"outboundSMSMessageRequest": {
				"resourceURL": "https://api.orange.com/smsmessaging/v1/outbound/tel:+2250000/requests/f42f42e0-2347-42ee-b027-2f882f7fa447"
			}
		}`,
		MockResponseStatus: 200,
		ExpectedHeaders: map[string]string{
			"Content-Type":  "application/json",
			"Accept":        "application/json",
			"Authorization": "Bearer ACCESS_TOKEN",
		},
		ExpectedRequestBody: `{"outboundSMSMessageRequest":{"address":"tel:+22507099573","senderAddress":"tel:+2250000","clientCorrelator":"10","outboundSMSTextMessage":{"message":"My pic!\nhttps://foo.bar/image.jpg"}}}`,
		SendPrep:            setSendURL,
	},
	{
		Label:              "No External Id",
		MsgText:            "No External ID",
		MsgURN:             "tel:+22507099573",
		ExpectedMsgStatus:  "E",
		MockResponseBody:   `{"outboundSMSMessageRequest":{}}`,
		MockResponseStatus: 200,
		ExpectedErrors:     []*courier.ChannelError{courier.ErrorResponseValueMissing("resourceURL")},
		ExpectedHeaders: map[string]string{
			"Content-Type":  "application/json",
			"Accept":        "application/json",
			"Authorization": "Bearer ACCESS_TOKEN",
		},
		ExpectedRequestBody: `{"outboundSMSMessageRequest":{"address":"tel:+22507099573","senderAddress":"tel:+2250000","clientCorrelator":"10","outboundSMSTextMessage":{"message":"No External ID"}}}`,
		SendPrep:            setSendURL,
	},
	{
		Label:               "Error Sending",
		MsgText:             "Error Message",
		MsgURN:              "tel:+22507099573",
		ExpectedMsgStatus:   "E",
		MockResponseBody:    `{"error":"failed"}`,
		MockResponseStatus:  401,
		ExpectedRequestBody: `{"outboundSMSMessageRequest":{"address":"tel:+22507099573","senderAddress":"tel:+2250000","clientCorrelator":"10","outboundSMSTextMessage":{"message":"Error Message"}}}`,
		SendPrep:            setSendURL,
	},
}

var senderNameSendTestCases = []OutgoingTestCase{
	{
		Label:              "Plain Send with Sender Name",
		MsgText:            "Simple Message",
		MsgURN:             "tel:+22507099573",
		ExpectedMsgStatus:  "W",
		ExpectedExternalID: "f42f42e0-2347-42ee-b027-2f882f7fa447",
		MockResponseBody: `{
			"outboundSMSMessageRequest": {
				"resourceURL": "https://api.orange.com/smsmessaging/v1/outbound/tel:+2250000/requests/f42f42e0-2347-42ee-b027-2f882f7fa447"
			}
		}`,
		MockResponseStatus: 201,
		ExpectedHeaders: map[string]string{
			"Content-Type":  "application/json",
			"Accept":        "application/json",
			"Authorization": "Bearer ACCESS_TOKEN",
		},
		ExpectedRequestBody: `{"outboundSMSMessageRequest":{"address":"tel:+22507099573","senderAddress":"tel:+2250000","senderName":"MyService","clientCorrelator":"10","outboundSMSTextMessage":{"message":"Simple Message"}}}`,
		SendPrep:            setSendURL,
	},
}

func TestOutgoing(t *testing.T) {
	defaultChannel := test.NewMockChannel(
		"8eb23e93-5ecb-45ba-b726-3b064e0c56ab",
		"OR",
		"9991",
		"CI",
		map[string]any{
			courier.ConfigAPIKey:      "orange-client-id",
			courier.ConfigAuthToken:   "orange-client-secret",
			configCountrySenderNumber: "+2250000",
		},
	)
	RunOutgoingTestCases(t, defaultChannel, newHandler(), defaultSendTestCases, []string{"orange-client-id", "orange-client-secret"}, setupBackend)

	senderNameChannel := test.NewMockChannel(
		"8eb23e93-5ecb-45ba-b726-3b064e0c56ab",
		"OR",
		"9991",
		"CI",
		map[string]any{
			courier.ConfigAPIKey:      "orange-client-id",
			courier.ConfigAuthToken:   "orange-client-secret",
			configCountrySenderNumber: "+2250000",
			configSenderName:          "MyService",
		},
	)
	RunOutgoingTestCases(t, senderNameChannel, newHandler(), senderNameSendTestCases, []string{"orange-client-id", "orange-client-secret"}, setupBackend)
}
