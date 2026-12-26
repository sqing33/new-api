package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stripe/stripe-go/v81"
	"github.com/stripe/stripe-go/v81/checkout/session"
	"github.com/stripe/stripe-go/v81/price"
	"github.com/stripe/stripe-go/v81/webhook"
)

var stripeAdaptor = &StripeAdaptor{}

// StripePayRequest represents a payment request for Stripe checkout.
type StripePayRequest struct {
	// Amount uses the configured display unit, including raw tokens in TOKENS mode.
	Amount int64 `json:"amount"`
	// PaymentMethod specifies the payment method (e.g., "stripe").
	PaymentMethod string `json:"payment_method"`
	// SuccessURL is the optional custom URL to redirect after successful payment.
	// If empty, defaults to the server's console log page.
	SuccessURL string `json:"success_url,omitempty"`
	// CancelURL is the optional custom URL to redirect when payment is canceled.
	// If empty, defaults to the server's console topup page.
	CancelURL string `json:"cancel_url,omitempty"`
}

type StripeAdaptor struct {
	currencyMu sync.Mutex
	priceID    string
	currency   stripe.Currency
	retryAfter time.Time
}

type stripeTopUpQuote struct {
	amount      int64
	creditQuota int
	creditUnits float64
	unitPrice   decimal.Decimal
	total       decimal.Decimal
}

func quoteStripeTopUp(amount int64, group string) (stripeTopUpQuote, error) {
	if minimum := minimumTopUp(setting.StripeMinTopUp); amount < minimum {
		return stripeTopUpQuote{}, common.NewMessage("Top-up amount cannot be less than {{min}}", map[string]any{"min": minimum})
	}
	q, err := unroundedTopUpQuantity(amount)
	if err != nil {
		return stripeTopUpQuote{}, err
	}
	// The limit is expressed in price units even when the request uses tokens.
	const maxUnits = 10000
	if q.units.GreaterThan(decimal.NewFromInt(maxUnits)) {
		maximum := int64(maxUnits)
		if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
			maximum = decimal.NewFromInt(maxUnits).Mul(decimal.NewFromFloat(common.QuotaPerUnit)).Floor().IntPart()
		}
		return stripeTopUpQuote{}, common.NewMessage("Top-up amount cannot exceed {{max}}", map[string]any{"max": maximum})
	}
	unitPrice := setting.StripeUnitPrice
	ratio, total := q.paymentTerms(unitPrice, group)
	total = total.Round(2)
	if total.LessThanOrEqual(decimal.New(1, -2)) {
		return stripeTopUpQuote{}, common.NewMessage("Payment amount is too low")
	}
	// Apply the group ratio before rounding. The preset discount affects only the charge.
	quota, err := validateCreditedQuota(q.unroundedQuota.Mul(ratio))
	if err != nil {
		return stripeTopUpQuote{}, err
	}
	return stripeTopUpQuote{
		amount:      q.wholeUnits(),
		creditUnits: q.units.Mul(ratio).InexactFloat64(),
		creditQuota: quota,
		unitPrice:   decimal.NewFromFloat(unitPrice),
		total:       total,
	}, nil
}

func checkedStripeQuote(c *gin.Context, id int, amount int64, group string) (stripeTopUpQuote, bool) {
	// Do not sell a new top-up if this deployment would reject its webhook.
	if !isStripeTopUpEnabled() {
		paymentError(c, common.NewMessage("Unsupported payment channel"))
		return stripeTopUpQuote{}, false
	}
	quote, err := quoteStripeTopUp(amount, group)
	if err == nil {
		err = model.ValidateTopUpQuotaCapacity(id, quote.creditQuota)
	}
	if err != nil {
		paymentError(c, err)
		return stripeTopUpQuote{}, false
	}
	return quote, true
}

// A Price's currency is immutable. Keep only the current ID on this node
// so editing a quantity does not trigger a Stripe call on every keystroke.
// Checkout still verifies the actual subtotal independently of this cache.
func (a *StripeAdaptor) previewCurrency(ctx context.Context) stripe.Currency {
	a.currencyMu.Lock()
	defer a.currencyMu.Unlock()
	id := setting.StripePriceId
	if id == a.priceID && (a.currency != "" || time.Now().Before(a.retryAfter)) {
		return a.currency
	}
	// Share the lookup across previews even if the first one is superseded.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	p, err := stripeTopUpPrice(ctx, id)
	a.priceID = id
	if err != nil || p == nil || p.Currency == "" {
		a.currency = ""
		a.retryAfter = time.Now().Add(10 * time.Second)
		return ""
	}
	a.currency = p.Currency
	return a.currency
}

func (a *StripeAdaptor) RequestAmount(c *gin.Context, req *StripePayRequest) {
	id := c.GetInt("id")
	group, err := model.GetUserGroup(id, true)
	if err != nil {
		paymentError(c, common.NewMessage("Failed to get the user group"))
		return
	}
	quote, ok := checkedStripeQuote(c, id, req.Amount, group)
	if !ok {
		return
	}
	direct := quote.usesConfiguredPrice()
	if !direct || !quote.total.IsInteger() {
		currency := a.previewCurrency(c.Request.Context())
		// A direct Price ID works with a Checkout-only restricted key.
		// An adjusted line item already requires read access to the Price.
		if currency == "" && !direct {
			paymentError(c, common.NewMessage("Failed to start payment"))
			return
		}
		if currency != "" {
			if _, err := stripeMinorAmount(quote.total, currency); err != nil {
				paymentError(c, common.NewMessage("Invalid top-up amount"))
				return
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{"message": "success", "data": quote.total.StringFixed(2)})
}

func (*StripeAdaptor) RequestPay(c *gin.Context, req *StripePayRequest) {
	if req.PaymentMethod != model.PaymentMethodStripe {
		paymentError(c, common.NewMessage("Unsupported payment channel"))
		return
	}
	if req.SuccessURL != "" && common.ValidateRedirectURL(req.SuccessURL) != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Payment success redirect URL is not in the trusted domain list"), gin.H{"data": ""})
		return
	}

	if req.CancelURL != "" && common.ValidateRedirectURL(req.CancelURL) != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Payment cancel redirect URL is not in the trusted domain list"), gin.H{"data": ""})
		return
	}

	id := c.GetInt("id")
	user, err := model.GetUserById(id, false)
	if err != nil || user == nil {
		paymentError(c, common.NewMessage("User does not exist"))
		return
	}
	quote, ok := checkedStripeQuote(c, id, req.Amount, user.Group)
	if !ok {
		return
	}

	checkout, err := createStripeTopUpSession(c.Request.Context(), user.StripeCustomer, user.Email, quote, req.SuccessURL, req.CancelURL)
	if err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Stripe 创建 Checkout Session 失败 user_id=%d amount=%d error=%q", id, req.Amount, err.Error()))
		paymentError(c, common.NewMessage("Failed to start payment"))
		return
	}
	// 订单号由服务端创建的 Checkout Session 推导，不再使用客户端可见的随机 reference
	referenceId := stripeTradeNo(checkout.ID)
	chargedMoney := quote.total.InexactFloat64()
	topUp := &model.TopUp{
		UserId:          id,
		Amount:          quote.amount,
		CreditQuota:     &quote.creditQuota,
		Money:           quote.creditUnits,
		CheckoutMoney:   &chargedMoney,
		TradeNo:         referenceId,
		PaymentMethod:   model.PaymentMethodStripe,
		PaymentProvider: model.PaymentProviderStripe,
		CreateTime:      time.Now().Unix(),
		Status:          common.TopUpStatusPending,
	}
	err = topUp.Insert()
	if err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Stripe 创建充值订单失败 user_id=%d trade_no=%s amount=%d error=%q", id, referenceId, req.Amount, err.Error()))
		paymentError(c, common.NewMessage("Failed to create order"))
		return
	}
	logger.LogInfo(c.Request.Context(), fmt.Sprintf("Stripe 充值订单创建成功 user_id=%d trade_no=%s amount=%d money=%.2f", id, referenceId, req.Amount, chargedMoney))
	c.JSON(http.StatusOK, gin.H{
		"message": "success",
		"data": gin.H{
			"pay_link": checkout.URL,
		},
	})
}

func RequestStripeAmount(c *gin.Context) {
	var req StripePayRequest
	err := c.ShouldBindJSON(&req)
	if err != nil {
		paymentError(c, common.NewMessage("Invalid parameters"))
		return
	}
	stripeAdaptor.RequestAmount(c, &req)
}

func RequestStripePay(c *gin.Context) {
	var req StripePayRequest
	err := c.ShouldBindJSON(&req)
	if err != nil {
		paymentError(c, common.NewMessage("Invalid parameters"))
		return
	}
	stripeAdaptor.RequestPay(c, &req)
}

func StripeWebhook(c *gin.Context) {
	ctx := c.Request.Context()
	if !isStripeWebhookEnabled() {
		logger.LogWarn(ctx, fmt.Sprintf("Stripe webhook 被拒绝 reason=webhook_disabled path=%q client_ip=%s", c.Request.RequestURI, c.ClientIP()))
		c.AbortWithStatus(http.StatusForbidden)
		return
	}

	payload, err := io.ReadAll(c.Request.Body)
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("Stripe webhook 读取请求体失败 path=%q client_ip=%s error=%q", c.Request.RequestURI, c.ClientIP(), err.Error()))
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}

	signature := c.GetHeader("Stripe-Signature")
	event, err := webhook.ConstructEventWithOptions(payload, signature, setting.StripeWebhookSecret, webhook.ConstructEventOptions{
		IgnoreAPIVersionMismatch: true,
	})

	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("Stripe webhook 验签失败 path=%q client_ip=%s error=%q", c.Request.RequestURI, c.ClientIP(), err.Error()))
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}

	callerIp := c.ClientIP()
	logger.LogInfo(ctx, fmt.Sprintf("Stripe webhook 验签成功 event_type=%s client_ip=%s path=%q", string(event.Type), callerIp, c.Request.RequestURI))
	// 验签通过也不代表 client_reference_id 可信：它由付款方创建 Checkout Session
	// 时提供。订单号一律从服务端看到的 Session ID 推导。
	tradeNo := stripeEventTradeNo(event)
	if tradeNo == "" {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	switch event.Type {
	case stripe.EventTypeCheckoutSessionCompleted:
		err = sessionCompleted(ctx, event, tradeNo, callerIp)
	case stripe.EventTypeCheckoutSessionExpired:
		sessionExpired(ctx, event, tradeNo)
	case stripe.EventTypeCheckoutSessionAsyncPaymentSucceeded:
		err = sessionAsyncPaymentSucceeded(ctx, event, tradeNo, callerIp)
	case stripe.EventTypeCheckoutSessionAsyncPaymentFailed:
		sessionAsyncPaymentFailed(ctx, tradeNo, callerIp)
	default:
		logger.LogInfo(ctx, fmt.Sprintf("Stripe webhook 忽略事件 event_type=%s client_ip=%s", string(event.Type), callerIp))
	}

	// A paid event is only acknowledged after the transaction commits. Stripe
	// also sends events for unrelated orders when an account is shared.
	if err != nil && !errors.Is(err, model.ErrTopUpNotFound) &&
		!errors.Is(err, model.ErrPaymentMethodMismatch) && !errors.Is(err, model.ErrTopUpStatusInvalid) &&
		!errors.Is(err, model.ErrSubscriptionOrderStatusInvalid) {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	c.Status(http.StatusOK)
}

func sessionCompleted(ctx context.Context, event stripe.Event, referenceId, callerIp string) error {
	customerId := event.GetObjectValue("customer")
	status := event.GetObjectValue("status")
	if "complete" != status {
		logger.LogWarn(ctx, common.LogText("Stripe checkout.completed has unexpected status, ignored trade_no=%s status=%s client_ip=%s", referenceId, status, callerIp))
		return nil
	}

	paymentStatus := event.GetObjectValue("payment_status")
	if paymentStatus != "paid" {
		logger.LogInfo(ctx, common.LogText("Stripe Checkout payment not completed, waiting for async result trade_no=%s payment_status=%s client_ip=%s", referenceId, paymentStatus, callerIp))
		return nil
	}

	return fulfillOrder(ctx, event, referenceId, customerId, callerIp)
}

// sessionAsyncPaymentSucceeded handles delayed payment methods (bank transfer, SEPA, etc.)
// that confirm payment after the checkout session completes.
func sessionAsyncPaymentSucceeded(ctx context.Context, event stripe.Event, referenceId, callerIp string) error {
	customerId := event.GetObjectValue("customer")
	logger.LogInfo(ctx, fmt.Sprintf("Stripe 异步支付成功 trade_no=%s client_ip=%s", referenceId, callerIp))

	return fulfillOrder(ctx, event, referenceId, customerId, callerIp)
}

// sessionAsyncPaymentFailed marks orders as failed when delayed payment methods
// ultimately fail (e.g. bank transfer not received, SEPA rejected).
func sessionAsyncPaymentFailed(ctx context.Context, referenceId, callerIp string) {
	logger.LogWarn(ctx, fmt.Sprintf("Stripe 异步支付失败 trade_no=%s client_ip=%s", referenceId, callerIp))

	if len(referenceId) == 0 {
		logger.LogWarn(ctx, fmt.Sprintf("Stripe 异步支付失败事件缺少订单号 client_ip=%s", callerIp))
		return
	}

	LockOrder(referenceId)
	defer UnlockOrder(referenceId)

	topUp := model.GetTopUpByTradeNo(referenceId)
	if topUp == nil {
		logger.LogWarn(ctx, fmt.Sprintf("Stripe 异步支付失败但本地订单不存在 trade_no=%s client_ip=%s", referenceId, callerIp))
		return
	}

	if topUp.PaymentProvider != model.PaymentProviderStripe {
		logger.LogWarn(ctx, fmt.Sprintf("Stripe 异步支付失败但订单支付网关不匹配 trade_no=%s payment_provider=%s client_ip=%s", referenceId, topUp.PaymentProvider, callerIp))
		return
	}

	if topUp.Status != common.TopUpStatusPending {
		logger.LogInfo(ctx, fmt.Sprintf("Stripe 异步支付失败但订单状态非 pending，忽略处理 trade_no=%s status=%s client_ip=%s", referenceId, topUp.Status, callerIp))
		return
	}

	topUp.Status = common.TopUpStatusFailed
	if err := topUp.Update(); err != nil {
		logger.LogError(ctx, fmt.Sprintf("Stripe 标记充值订单失败状态失败 trade_no=%s client_ip=%s error=%q", referenceId, callerIp, err.Error()))
		return
	}
	logger.LogInfo(ctx, fmt.Sprintf("Stripe 充值订单已标记为失败 trade_no=%s client_ip=%s", referenceId, callerIp))
}

// fulfillOrder is the shared logic for crediting quota after payment is confirmed.
func fulfillOrder(ctx context.Context, event stripe.Event, referenceId string, customerId string, callerIp string) error {
	if len(referenceId) == 0 {
		logger.LogWarn(ctx, common.LogText("Stripe order completion missing order number client_ip=%s", callerIp))
		return nil
	}

	LockOrder(referenceId)
	defer UnlockOrder(referenceId)
	payload := map[string]any{
		"customer":     customerId,
		"amount_total": event.GetObjectValue("amount_total"),
		"currency":     strings.ToUpper(event.GetObjectValue("currency")),
		"event_type":   string(event.Type),
	}
	if err := model.CompleteSubscriptionOrder(referenceId, common.GetJsonString(payload), model.PaymentProviderStripe, ""); err == nil {
		logger.LogInfo(ctx, common.LogText("Stripe subscription order processed trade_no=%s event_type=%s client_ip=%s", referenceId, string(event.Type), callerIp))
		return nil
	} else if err != nil && !errors.Is(err, model.ErrSubscriptionOrderNotFound) {
		logger.LogError(ctx, common.LogText("Stripe subscription order processing failed trade_no=%s event_type=%s client_ip=%s error=%q", referenceId, string(event.Type), callerIp, err.Error()))
		return err
	}

	err := model.Recharge(referenceId, customerId, callerIp)
	if err != nil {
		logger.LogError(ctx, common.LogText("Stripe top-up processing failed trade_no=%s event_type=%s client_ip=%s error=%q", referenceId, string(event.Type), callerIp, err.Error()))
		return err
	}

	total, _ := strconv.ParseFloat(event.GetObjectValue("amount_total"), 64)
	currency := strings.ToUpper(event.GetObjectValue("currency"))
	logger.LogInfo(ctx, common.LogText("Stripe top-up succeeded trade_no=%s amount_total=%.2f currency=%s event_type=%s client_ip=%s", referenceId, total/100, currency, string(event.Type), callerIp))
	return nil
}

func sessionExpired(ctx context.Context, event stripe.Event, referenceId string) {
	status := event.GetObjectValue("status")
	if "expired" != status {
		logger.LogWarn(ctx, fmt.Sprintf("Stripe checkout.expired 状态异常，忽略处理 trade_no=%s status=%s", referenceId, status))
		return
	}

	if len(referenceId) == 0 {
		logger.LogWarn(ctx, "Stripe checkout.expired 缺少订单号")
		return
	}

	// Subscription order expiration
	LockOrder(referenceId)
	defer UnlockOrder(referenceId)
	if err := model.ExpireSubscriptionOrder(referenceId, model.PaymentProviderStripe); err == nil {
		logger.LogInfo(ctx, fmt.Sprintf("Stripe 订阅订单已过期 trade_no=%s", referenceId))
		return
	} else if err != nil && !errors.Is(err, model.ErrSubscriptionOrderNotFound) {
		logger.LogError(ctx, fmt.Sprintf("Stripe 订阅订单过期处理失败 trade_no=%s error=%q", referenceId, err.Error()))
		return
	}

	err := model.UpdatePendingTopUpStatus(referenceId, model.PaymentProviderStripe, common.TopUpStatusExpired)
	if errors.Is(err, model.ErrTopUpNotFound) {
		logger.LogWarn(ctx, fmt.Sprintf("Stripe 充值订单不存在，无法标记过期 trade_no=%s", referenceId))
		return
	}
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("Stripe 充值订单过期处理失败 trade_no=%s error=%q", referenceId, err.Error()))
		return
	}

	logger.LogInfo(ctx, fmt.Sprintf("Stripe 充值订单已过期 trade_no=%s", referenceId))
}

// genStripeLink generates a Stripe Checkout session URL for payment.
// It creates a new checkout session with the specified parameters and returns the payment URL.
//
// Parameters:
//   - referenceId: unique reference identifier for the transaction
//   - customerId: existing Stripe customer ID (empty string if new customer)
//   - email: customer email address for new customer creation
//   - amount: quantity of units to purchase
//   - successURL: custom URL to redirect after successful payment (empty for default)
//   - cancelURL: custom URL to redirect when payment is canceled (empty for default)
//
// Returns the checkout session URL or an error if the session creation fails.
// stripeTradeNo 用服务端创建的 Checkout Session ID 推导本地订单号：订单因此绑定
// 到具体这一笔 Session，同时不在钱包账单里暴露 Session ID 本身。
func stripeTradeNo(sessionID string) string {
	if sessionID == "" {
		return ""
	}
	return fmt.Sprintf("stripe_%x", common.Sha256Raw([]byte(sessionID))[:16])
}

// stripeEventTradeNo 从 webhook 事件里可信的 Checkout Session ID 推导订单号。
// client_reference_id 由付款方创建会话时自行填写，不能作为订单凭据。
func stripeEventTradeNo(event stripe.Event) string {
	if event.Data == nil {
		return ""
	}
	sessionID, _ := event.Data.Object["id"].(string)
	return stripeTradeNo(sessionID)
}

// A Stripe Price may specify fractional minor units. Only a charge must
// be integral. See https://docs.stripe.com/currencies.
func stripeMinorUnits(amount decimal.Decimal, currency stripe.Currency) decimal.Decimal {
	switch currency {
	case "bhd", "jod", "kwd", "omr", "tnd":
		// Stripe UAE supports these currencies in thousandths. The quote
		// is rounded to two decimals so the last digit is always zero.
		return amount.Shift(3)
	case "bif", "clp", "djf", "gnf", "jpy", "kmf", "krw", "mga", "pyg", "rwf", "vnd", "vuv", "xaf", "xof", "xpf":
		return amount
	default:
		return amount.Shift(2)
	}
}

func stripeMinorAmount(amount decimal.Decimal, currency stripe.Currency) (int64, error) {
	if currency == "" {
		return 0, errors.New("missing Stripe currency")
	}
	// ISK and UGX require two trailing zeroes even for whole-unit charges.
	if (currency == "isk" || currency == "ugx") && !amount.IsInteger() {
		return 0, errors.New("Stripe currency requires whole units")
	}
	amount = stripeMinorUnits(amount, currency)
	if !amount.IsPositive() || !amount.IsInteger() || amount.GreaterThan(decimal.NewFromInt(math.MaxInt64)) {
		return 0, errors.New("amount cannot be represented in Stripe currency")
	}
	return amount.IntPart(), nil
}

func stripeTopUpPrice(ctx context.Context, id string) (*stripe.Price, error) {
	key := setting.StripeApiSecret
	if id == "" || (!strings.HasPrefix(key, "sk_") && !strings.HasPrefix(key, "rk_")) {
		return nil, errors.New("invalid Stripe price configuration")
	}
	client := price.Client{B: stripe.GetBackend(stripe.APIBackend), Key: key}
	params := &stripe.PriceParams{}
	params.Context = ctx
	return client.Get(id, params)
}

func (q stripeTopUpQuote) usesConfiguredPrice() bool {
	return q.amount > 0 && q.unitPrice.Mul(decimal.NewFromInt(q.amount)).Equal(q.total)
}

func (q stripeTopUpQuote) lineItem(ctx context.Context) (*stripe.CheckoutSessionLineItemParams, error) {
	priceID := setting.StripePriceId
	// Ordinary whole-unit purchases keep using the configured Price directly.
	if q.usesConfiguredPrice() {
		return &stripe.CheckoutSessionLineItemParams{Price: stripe.String(priceID), Quantity: stripe.Int64(q.amount)}, nil
	}
	// Use the adjusted total without changing the number of units purchased.
	// Keep the configured product, currency and tax behavior for the inline price.
	p, err := stripeTopUpPrice(ctx, priceID)
	if err != nil {
		return nil, err
	}
	if !p.Active || p.Type != stripe.PriceTypeOneTime || p.BillingScheme != stripe.PriceBillingSchemePerUnit ||
		p.CustomUnitAmount != nil || p.TransformQuantity != nil || p.Product == nil || p.Product.ID == "" {
		return nil, errors.New("Stripe top-up requires an active one-time per-unit price")
	}
	unit := decimal.NewFromInt(p.UnitAmount)
	if p.UnitAmountDecimal > 0 && !math.IsInf(p.UnitAmountDecimal, 0) {
		unit = decimal.NewFromFloat(p.UnitAmountDecimal)
	}
	if !stripeMinorUnits(q.unitPrice, p.Currency).Equal(unit) {
		return nil, errors.New("Stripe price differs from the configured top-up unit price")
	}
	total, err := stripeMinorAmount(q.total, p.Currency)
	if err != nil {
		return nil, err
	}
	data := &stripe.CheckoutSessionLineItemPriceDataParams{
		Currency:   stripe.String(string(p.Currency)),
		Product:    stripe.String(p.Product.ID),
		UnitAmount: stripe.Int64(total),
	}
	if p.TaxBehavior == stripe.PriceTaxBehaviorExclusive || p.TaxBehavior == stripe.PriceTaxBehaviorInclusive {
		data.TaxBehavior = stripe.String(string(p.TaxBehavior))
	}
	return &stripe.CheckoutSessionLineItemParams{PriceData: data, Quantity: stripe.Int64(1)}, nil
}

func createStripeTopUpSession(ctx context.Context, customerId, email string, quote stripeTopUpQuote, successURL, cancelURL string) (*stripe.CheckoutSession, error) {
	if !strings.HasPrefix(setting.StripeApiSecret, "sk_") && !strings.HasPrefix(setting.StripeApiSecret, "rk_") {
		return nil, fmt.Errorf("无效的Stripe API密钥")
	}
	item, err := quote.lineItem(ctx)
	if err != nil {
		return nil, err
	}

	// Use custom URLs if provided, otherwise use defaults
	if successURL == "" {
		successURL = paymentReturnPath("/usage-logs")
	}
	if cancelURL == "" {
		cancelURL = paymentReturnPath("/wallet")
	}

	params := &stripe.CheckoutSessionParams{
		SuccessURL:          stripe.String(successURL),
		CancelURL:           stripe.String(cancelURL),
		LineItems:           []*stripe.CheckoutSessionLineItemParams{item},
		Mode:                stripe.String(string(stripe.CheckoutSessionModePayment)),
		AllowPromotionCodes: stripe.Bool(setting.StripePromotionCodesEnabled),
	}

	params.Context = ctx
	checkout, err := createStripeCheckoutSession(params, customerId, email)
	if err != nil {
		return nil, err
	}
	// Compare before customer-entered promotion codes and taxes.
	expected, err := stripeMinorAmount(quote.total, checkout.Currency)
	if err != nil || checkout.AmountSubtotal != expected {
		if checkout.Status == stripe.CheckoutSessionStatusOpen {
			client := session.Client{B: stripe.GetBackend(stripe.APIBackend), Key: setting.StripeApiSecret}
			expire := &stripe.CheckoutSessionExpireParams{}
			expire.Context = ctx
			if _, expireErr := client.Expire(checkout.ID, expire); expireErr != nil {
				return nil, fmt.Errorf("failed to expire Stripe Checkout with mismatched subtotal: %w", expireErr)
			}
		}
		return nil, errors.New("Stripe Checkout subtotal differs from the top-up quote")
	}
	return checkout, nil
}

// createStripeCheckoutSession 统一设置客户信息并创建会话。密钥按请求传入，
// 不再改写全局 stripe.Key。
func createStripeCheckoutSession(params *stripe.CheckoutSessionParams, customerId, email string) (*stripe.CheckoutSession, error) {
	if customerId == "" {
		if email != "" {
			params.CustomerEmail = stripe.String(email)
		}
		params.CustomerCreation = stripe.String(string(stripe.CheckoutSessionCustomerCreationAlways))
	} else {
		params.Customer = stripe.String(customerId)
	}

	client := session.Client{B: stripe.GetBackend(stripe.APIBackend), Key: setting.StripeApiSecret}
	checkout, err := client.New(params)
	if err != nil {
		return nil, err
	}
	if checkout.ID == "" || checkout.URL == "" {
		return nil, errors.New("Stripe 返回的 Checkout Session 不完整")
	}
	return checkout, nil
}
