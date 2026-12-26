/*
Copyright (C) 2025 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/

// 后端把提示文案以英文源文本作为 message_key 下发（与 web/src 语言包同一套键），
// 并保留渲染后的英文原文在 message 里。classic 只认 message 时会显示英文。
// 这里集中维护订阅、套餐及支付订单相关 key 的中文文案，params 按 {{name}} 插值；
// 未收录的 key 原样回退英文 message，保证不会比现在更差。
const API_MESSAGE_ZH = {
  // 订阅 / 套餐
  'Invalid parameters': '无效的参数',
  'Invalid ID': '无效的 ID',
  'Invalid user ID': '无效的用户 ID',
  'Invalid subscription ID': '无效的订阅 ID',
  'User does not exist': '用户不存在',
  'Subscription plan title cannot be empty': '套餐标题不能为空',
  'Price cannot be negative': '价格不能为负数',
  'Price cannot exceed 9999': '价格不能超过 9999',
  'Purchase limit cannot be negative': '购买上限不能为负数',
  'Total quota cannot be negative': '总额度不能为负数',
  'Upgrade group does not exist': '升级分组不存在',
  'Upgrade group cannot be a protected group': '受保护分组不能设为升级分组',
  'Downgrade group does not exist': '降级分组不存在',
  'Downgrade group cannot be a protected group': '受保护分组不能设为降级分组',
  'Custom reset cycle must be greater than 0 seconds':
    '自定义重置周期必须大于 0 秒',
  'Subscription plan is not enabled': '套餐未启用',
  'This plan does not allow balance redemption': '该套餐不允许使用余额兑换',
  'Insufficient balance': '余额不足',
  'Quota unit is misconfigured': '额度单位配置错误',
  'Purchase limit for this plan has been reached': '已达到该套餐购买上限',
  'This user has no active subscription to this plan':
    '该用户没有此套餐的有效订阅',
  'User group will be upgraded to {{group}}': '用户分组将升级到 {{group}}',
  'User group will be reverted to {{group}}': '用户分组将回退到 {{group}}',
  'Plan amount is too low': '套餐金额过低',
  // 订阅支付渠道
  'StripePriceId is not configured for this plan':
    '该套餐未配置 Stripe 价格 ID',
  'Stripe is not configured or key is invalid': 'Stripe 未配置或密钥无效',
  'Stripe webhook is not configured': 'Stripe Webhook 未配置',
  'CreemProductId is not configured for this plan':
    '该套餐未配置 Creem 产品 ID',
  'Creem webhook is not configured': 'Creem Webhook 未配置',
  'WaffoPancakeProductId is not configured for this plan':
    '该套餐未配置 Waffo Pancake 产品 ID',
  'Waffo Pancake is not configured or key is invalid':
    'Waffo Pancake 未配置或密钥无效',
  'Payment method does not exist': '支付方式不存在',
  'Failed to start payment': '发起支付失败',
  'Failed to create order': '创建订单失败',
  'Callback URL configuration error': '回调地址配置错误',
  'Payment information has not been configured by administrator':
    '管理员尚未配置支付信息',
  'Payment, redemption, subscription, and invitation reward features are disabled. The administrator must confirm compliance terms before enabling them.':
    '支付、兑换码、订阅和邀请返利功能已禁用，需管理员确认合规声明后才能启用。',
  'Please confirm the compliance statement': '请确认合规声明',
  // 充值订单 / 支付
  'Top-up amount cannot be less than {{min}}': '充值数量不能小于 {{min}}',
  'Top-up amount cannot exceed {{max}}': '充值数量不能超过 {{max}}',
  'Top-up quota exceeds the range the system can represent':
    '充值额度超出系统可表示范围',
  'Top-up quota must be greater than 0': '充值额度必须大于 0',
  'Invalid top-up amount': '充值数量无效',
  'Failed to get the user group': '获取用户分组失败',
  'Payment success redirect URL is not in the trusted domain list':
    '支付成功重定向URL不在可信任域名列表中',
  'Payment cancel redirect URL is not in the trusted domain list':
    '支付取消重定向URL不在可信任域名列表中',
  'Payment amount is too low': '支付金额过低',
  'Waffo payment is not enabled': 'Waffo 支付未启用',
  'Unsupported payment method': '不支持的支付方式',
  'Payment configuration error': '支付配置错误',
  'Unsupported payment channel': '不支持的支付渠道',
  'Please select a product': '请选择产品',
  'Product configuration error': '产品配置错误',
  'Product does not exist': '产品不存在',
  'Failed to save configuration': '保存配置失败',
  'Waffo Pancake credentials are not configured': 'Waffo Pancake 凭证未配置',
  'Failed to fetch the catalog': '拉取商品目录失败',
  'Plan name cannot be empty': '套餐名称不能为空',
  'Plan price cannot be empty': '套餐价格不能为空',
  'Waffo Pancake is not fully configured. Complete the gateway binding in payment settings first.':
    'Waffo Pancake 未完成配置，请先在支付设置中完成网关绑定',
  'Failed to create the plan product': '创建套餐商品失败',
  'Failed to fetch the product list': '拉取商品列表失败',
  'Waffo Pancake configuration is incomplete': 'Waffo Pancake 配置不完整',
};

const PLACEHOLDER_PATTERN = /\{\{\s*([^{}\s]+)\s*\}\}/g;

function interpolateMessage(template, params) {
  if (!params || typeof params !== 'object') return template;
  return template.replace(PLACEHOLDER_PATTERN, (match, rawName) => {
    const name = rawName.trim();
    if (!Object.prototype.hasOwnProperty.call(params, name)) return match;
    const value = params[name];
    if (value === undefined || value === null) return match;
    try {
      return String(value);
    } catch (e) {
      return match;
    }
  });
}

export function translateApiMessage(key, params) {
  if (typeof key !== 'string' || !key) return '';
  if (!Object.prototype.hasOwnProperty.call(API_MESSAGE_ZH, key)) return '';
  return interpolateMessage(API_MESSAGE_ZH[key], params);
}

function readableText(value) {
  if (typeof value !== 'string') return '';
  const text = value.trim();
  if (!text) return '';
  const lower = text.toLowerCase();
  // 支付接口用 success/error 表示状态，不是可展示文案
  if (lower === 'success' || lower === 'error') return '';
  // 代理返回的 HTML 错误页不作为提示
  if (text.startsWith('<')) return '';
  return text;
}

function hasMessageKey(payload, depth = 0) {
  if (!payload || typeof payload !== 'object' || depth > 2) return false;
  if (typeof payload.message_key === 'string' && payload.message_key.trim()) {
    return true;
  }
  if (
    payload.data &&
    typeof payload.data === 'object' &&
    !Array.isArray(payload.data)
  ) {
    return hasMessageKey(payload.data, depth + 1);
  }
  return false;
}

function resolveMessagePayload(payload, depth = 0) {
  if (!payload || typeof payload !== 'object' || depth > 2) return '';
  if (typeof payload.message_key === 'string' && payload.message_key.trim()) {
    const key = payload.message_key.trim();
    const translated = translateApiMessage(key, payload.message_params);
    if (translated) return translated;
    const raw =
      readableText(payload.message) ||
      (typeof payload.data === 'string' ? readableText(payload.data) : '');
    // 缺 key 时回退英文原文；原文也为空时用插值后的 key，至少不是空白
    return raw || interpolateMessage(key, payload.message_params);
  }
  const raw =
    readableText(payload.message) ||
    (typeof payload.data === 'string' ? readableText(payload.data) : '');
  if (raw) return raw;
  if (
    payload.data &&
    typeof payload.data === 'object' &&
    !Array.isArray(payload.data)
  ) {
    return resolveMessagePayload(payload.data, depth + 1);
  }
  return '';
}

function isErrorLike(source) {
  return (
    source instanceof Error ||
    source.name === 'AxiosError' ||
    source.isAxiosError === true
  );
}

// 从接口响应或错误对象取提示文案。
// 支持：res.data（ApiErrorT / paymentError / subscriptionChangeSuccess）、
// AxiosError、普通 Error、字符串。找不到任何文案时返回 fallback。
export function getApiMessage(source, fallback = '') {
  try {
    if (source === undefined || source === null || source === '') {
      return fallback || '';
    }
    if (typeof source === 'string') {
      return readableText(source) || fallback || source;
    }
    if (typeof source !== 'object') {
      return fallback || String(source);
    }
    const errorResponse = source.response;
    if (errorResponse || isErrorLike(source)) {
      const payload =
        errorResponse && errorResponse.data !== undefined
          ? errorResponse.data
          : source.data;
      if (hasMessageKey(payload)) {
        const resolved = resolveMessagePayload(payload);
        if (resolved) return resolved;
      }
      // 非 message_key 类错误保留调用方原来的中文兜底，避免露出 Axios 技术文案
      if (fallback) return fallback;
      return (
        resolveMessagePayload(payload) || readableText(source.message) || ''
      );
    }
    const resolved = resolveMessagePayload(source);
    if (resolved) return resolved;
    return fallback || readableText(source.message) || '';
  } catch (e) {
    return fallback || '';
  }
}
